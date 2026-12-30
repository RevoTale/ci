package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"golang.org/x/mod/semver"
)

var errAsset = errors.New("release asset does not match the approved manifest")

type githubRelease struct {
	Tag        string `json:"tag_name"` //nolint:tagliatelle // GitHub REST field name.
	Body       string
	ID         int64
	Draft      bool
	Prerelease bool
	makeLatest bool
}

func (r githubRelease) path() string {
	return "/releases/" + strconv.FormatInt(r.ID, 10)
}

func (r githubRelease) matches(tag, notes string) bool {
	return r.ID > 0 && r.Tag == tag && r.Body == notes && !r.Prerelease
}

type githubAsset struct {
	Size                *int64
	Name, Digest, State string
	ID                  int64
}

// Inspect existing GitHub state before writing any public image tag. Finish
// repeats these reads because a registry copy can take several minutes.
func (g *GitHub) checkRelease(ctx context.Context, tag, sha, notes string, assets map[string]string) error {
	if err := g.verifyRef(ctx, tag, sha); err != nil {
		return err
	}

	paths, err := indexAssets(assets)
	if err != nil {
		return err
	}

	release, err := g.findRelease(ctx, tag, notes)
	if err != nil || release.ID == 0 {
		return err
	}

	_, err = g.checkAssets(ctx, release, paths, assets)

	return err
}

// Finish resumes a draft, verifies its exact set of files and publishes it last.
// Assets map local paths to approved SHA-256 hex digests.
func (g *GitHub) Finish(ctx context.Context, tag, sha, notes string, assets map[string]string) error {
	if err := g.verifyRef(ctx, tag, sha); err != nil {
		return err
	}

	paths, err := indexAssets(assets)
	if err != nil {
		return err
	}

	release, err := g.findOrDraft(ctx, tag, sha, notes)
	if err != nil {
		return err
	}

	if err := g.syncAssets(ctx, release, paths, assets); err != nil {
		return err
	}

	if err := g.verifyRef(ctx, tag, sha); err != nil {
		return err
	}

	if !release.Draft {
		return nil
	}

	return g.publish(ctx, release, sha)
}

func (g *GitHub) verifyRef(ctx context.Context, tag, sha string) error {
	actual, err := g.Lookup(ctx, tag)
	if err != nil {
		return err
	}

	if actual == "" || actual != sha {
		return fmt.Errorf("%w: %s expected %s, got %q", errConflict, tag, sha, actual)
	}

	return nil
}

func indexAssets(assets map[string]string) (map[string]string, error) {
	paths := make(map[string]string, len(assets))
	filename := regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9._+-]*$`)
	digest := regexp.MustCompile(`^[0-9a-f]{64}$`)

	for path, hash := range assets {
		name := filepath.Base(path)
		if !filename.MatchString(name) || paths[name] != "" || !digest.MatchString(hash) {
			return nil, fmt.Errorf("%w: %q", errAsset, name)
		}

		paths[name] = path
	}

	return paths, nil
}

func (g *GitHub) findRelease(ctx context.Context, tag, notes string) (githubRelease, error) {
	// The release-by-tag endpoint only returns published releases.
	all, err := githubList[githubRelease](ctx, g, "/releases")
	if err != nil {
		return githubRelease{}, err
	}

	release := githubRelease{Tag: tag}

	for _, item := range all {
		if item.Tag == tag {
			if release.ID != 0 || !item.matches(tag, notes) {
				return githubRelease{}, fmt.Errorf("%w: conflicting release for %s", errConflict, tag)
			}

			release = item
		}
	}

	release.makeLatest = !slices.ContainsFunc(all, release.hasNewerStable)

	return release, nil
}

func (g *GitHub) findOrDraft(ctx context.Context, tag, sha, notes string) (githubRelease, error) {
	release, err := g.findRelease(ctx, tag, notes)
	if err != nil || release.ID != 0 {
		return release, err
	}

	draft, err := g.draft(ctx, tag, sha, notes)
	draft.makeLatest = release.makeLatest

	return draft, err
}

func (r githubRelease) hasNewerStable(other githubRelease) bool {
	return !other.Draft && !other.Prerelease && ValidTag(other.Tag) && ValidTag(r.Tag) &&
		semver.Compare(other.Tag, r.Tag) > 0
}

func (g *GitHub) draft(ctx context.Context, tag, sha, notes string) (githubRelease, error) {
	var release githubRelease

	payload := map[string]any{"tag_name": tag, "name": tag, "body": notes, "draft": true}
	g.targetRelease(payload, sha)

	if err := g.Do(ctx, http.MethodPost, "/releases", payload, &release); err != nil {
		return githubRelease{}, err
	}

	if !release.Draft || !release.matches(tag, notes) {
		return githubRelease{}, errGitHub
	}

	return release, nil
}

func (g *GitHub) checkAssets(
	ctx context.Context, release githubRelease, paths, assets map[string]string,
) (map[string]int64, error) {
	present, err := githubList[githubAsset](ctx, g, release.path()+"/assets")
	if err != nil {
		return nil, err
	}

	return release.pendingAssets(present, paths, assets)
}

func (g *GitHub) syncAssets(ctx context.Context, release githubRelease, paths, assets map[string]string) error {
	starters, err := g.checkAssets(ctx, release, paths, assets)
	if err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(paths)) {
		if id := starters[name]; id > 0 {
			endpoint := "/releases/assets/" + strconv.FormatInt(id, 10)
			if err := g.Do(ctx, http.MethodDelete, endpoint, nil, nil); err != nil {
				return fmt.Errorf("remove interrupted upload %s: %w", name, err)
			}
		}

		path := paths[name]
		if err := g.uploadAsset(ctx, release, path, assets[path]); err != nil {
			return err
		}
	}

	return nil
}

// Validate the entire draft before deleting any empty starter left by a 502.
// Only the expected file names on this release are eligible for another upload.
func (r githubRelease) pendingAssets(
	present []githubAsset, paths, assets map[string]string,
) (map[string]int64, error) {
	starters := make(map[string]int64)

	for _, asset := range present {
		path, found := paths[asset.Name]
		if !found || starters[asset.Name] != 0 {
			return nil, fmt.Errorf("%w: %s", errAsset, asset.Name)
		}

		if r.Draft && asset.emptyStarter() {
			starters[asset.Name] = asset.ID

			continue
		}

		if err := asset.verify(asset.Name, assets[path]); err != nil {
			return nil, err
		}

		delete(paths, asset.Name)
	}

	if len(paths) > 0 && !r.Draft {
		return nil, fmt.Errorf("%w: incomplete published release", errAsset)
	}

	return starters, nil
}

func (asset githubAsset) emptyStarter() bool {
	return asset.State == "starter" && asset.ID > 0 && asset.Size != nil && *asset.Size == 0 && asset.Digest == ""
}

func (g *GitHub) uploadAsset(ctx context.Context, release githubRelease, path, hash string) error {
	name := filepath.Base(path)

	file, err := os.OpenInRoot(filepath.Dir(path), name)
	if err != nil {
		return fmt.Errorf("open asset %s: %w", name, err)
	}

	endpoint := release.path() + "/assets"
	uploadErr := g.transfer(ctx, file, endpoint, name, hash)

	if err := file.Close(); err != nil {
		return fmt.Errorf("close asset %s: %w", name, err)
	}

	return uploadErr
}

func (g *GitHub) transfer(ctx context.Context, file *os.File, endpoint, name, hash string) error {
	layer, err := fileLayer(file)
	if err != nil {
		return err
	}

	if layer.Digest.Encoded() != hash {
		return errAsset
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadAPI, io.NewSectionReader(file, 0, layer.Size))
	if err != nil {
		return fmt.Errorf("create asset request: %w", err)
	}

	req.URL.Path += g.Repo + endpoint
	req.URL.RawQuery = "name=" + url.QueryEscape(name)
	req.ContentLength = layer.Size
	req.Header.Set("Content-Type", "application/octet-stream")

	var asset githubAsset
	if err := g.send(req, &asset); err != nil {
		return err
	}

	return asset.verify(name, hash)
}

func (asset githubAsset) verify(name, hash string) error {
	if asset.Name != name || asset.Digest != "sha256:"+hash || asset.State != "uploaded" {
		return fmt.Errorf("%w: %s", errAsset, name)
	}

	return nil
}

// Actions can only publish an existing protected tag. Resubmitting an old
// target SHA after workflows change can require unavailable workflow permissions.
func (g *GitHub) targetRelease(payload map[string]any, sha string) {
	if !g.actions {
		payload["target_commitish"] = sha
	}
}

func (g *GitHub) publish(ctx context.Context, release githubRelease, sha string) error {
	var result githubRelease

	payload := map[string]any{"draft": false, "make_latest": strconv.FormatBool(release.makeLatest)}
	g.targetRelease(payload, sha)

	if err := g.Do(ctx, http.MethodPatch, release.path(), payload, &result); err != nil {
		return err
	}

	if result.ID != release.ID || result.Draft || !result.matches(release.Tag, release.Body) {
		return errGitHub
	}

	return g.verifyRef(ctx, result.Tag, sha)
}
