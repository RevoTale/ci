package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	successState    = "success"
	planRepo        = "uci/manifests"
	planStatus      = "uci/candidate"
	candidatePrefix = "candidate-"
	assetPrefix     = "uci/files/"
	snapshotPath    = ".uci/images.json"
	workDir         = ".uci"
)

var errPlan = errors.New("release manifest missing, stale or inconsistent")

// Cycle is read from the protected workflow. Repository names are relative to
// their configured registry prefixes. File paths are explicit, never globs.
type Cycle struct {
	Forge                            *GitHub
	Store, Public                    *Registry
	Commit, Tree, Environment, Owner string
	Images, Files                    []string
}

// Manifest is the immutable approval boundary. The release tag never selects inputs.
type Manifest struct {
	Images      map[string]string `json:"images"`
	Files       map[string]File   `json:"files"`
	Version     string            `json:"version"`
	Environment string            `json:"environment"`
	Source      Source            `json:"source"`
	Checks      []string          `json:"checks"`
}

// File identifies both the OCI artifact and the bytes served by GitHub.
type File struct {
	Digest string `json:"digest"`
	SHA256 string `json:"sha256"`
}

func sameNames[V any](entries map[string]V, names []string) bool {
	sorted := slices.Clone(names)
	slices.Sort(sorted)

	return slices.Equal(slices.Sorted(maps.Keys(entries)), sorted)
}

// Stage stores a multi-platform layout only under the release PR head.
func (c Cycle) Stage(ctx context.Context, image, path string) error {
	if !slices.Contains(c.Images, image) {
		return errInput
	}

	if _, err := c.revision(ctx); err != nil {
		return err
	}

	tag := candidatePrefix + c.Commit

	existing, err := c.Store.Resolve(ctx, image, tag)
	if err != nil {
		return err
	}

	if existing == "" {
		existing, err = c.Store.PublishLayout(ctx, image, tag, path)
		if err != nil {
			return err
		}
	}

	return c.Store.VerifyImage(ctx, image, existing)
}

// Seal runs only after artifact and consumer tests have succeeded.
func (c Cycle) Seal(ctx context.Context, tag string) (string, error) {
	source, err := c.revision(ctx)
	if err != nil {
		return "", err
	}

	plan := Manifest{Source: source, Checks: c.requiredChecks(), Version: tag, Environment: c.Environment,
		Images: make(map[string]string), Files: make(map[string]File)}

	if err = c.collectArtifacts(ctx, &plan); err != nil {
		return "", err
	}

	if !c.matches(plan, source, tag) || !verifiedSnapshot(plan.Images) {
		return "", errPlan
	}

	return c.save(ctx, plan)
}

func fileRepo(path string) string {
	return assetPrefix + strings.ToLower(filepath.Base(path))
}

// Load verifies the immutable OCI record against the PR status and merged tree.
func (c Cycle) Load(ctx context.Context, pull Merge, tag string) (Manifest, error) {
	var plan Manifest

	if !pull.matches(pull.Source, c.Commit) || pull.Source.Tree != c.Tree {
		return plan, errUnverified
	}

	hash, err := c.Store.Resolve(ctx, planRepo, candidatePrefix+pull.Source.HeadSHA)
	if err != nil || !validDigest(hash) {
		return plan, errors.Join(errPlan, err)
	}

	if err = c.checkStatus(ctx, pull.Source.HeadSHA, hash); err != nil {
		return plan, err
	}

	raw, err := c.Store.Get(ctx, planRepo, hash)
	if err != nil {
		return plan, err
	}

	if err = json.Unmarshal(raw, &plan); err != nil || !c.matches(plan, pull.Source, tag) {
		return Manifest{}, errors.Join(errPlan, err)
	}

	return plan, nil
}

// Main handles a protected default-branch push. A release cannot fall back to
// preparing another PR when its candidate is missing.
func (c Cycle) Main(ctx context.Context) error {
	pull, err := c.Forge.Merged(ctx, c.Commit)
	if err != nil {
		return err
	}

	if !pull.Merged {
		return c.Forge.Prepare(ctx, c.Commit)
	}

	tag, _, err := releaseNotes()
	if err != nil {
		return err
	}

	plan, err := c.Load(ctx, pull, tag)
	if err != nil {
		return err
	}

	return pull.EnsureTag(ctx, c.Forge, plan.Source, c.Commit, plan.Version)
}

func releaseNotes() (string, string, error) {
	body, err := os.ReadFile(changeFile)
	if err != nil {
		return "", "", fmt.Errorf("read changelog: %w", err)
	}

	tag, err := Version(string(body))
	_, notes, _ := strings.Cut(string(body), "\n## ")
	notes, _, _ = strings.Cut(notes, "\n## ")

	return tag, "## " + strings.TrimSpace(notes), err
}

// Publish never calls a compiler, Docker or a build task.
func (c Cycle) Publish(ctx context.Context, tag string) error {
	version, notes, err := releaseNotes()
	if err != nil || version != tag {
		return errors.Join(errPlan, err)
	}

	if err = c.Forge.verifyRef(ctx, tag, c.Commit); err != nil {
		return err
	}

	pull, err := c.Forge.Merged(ctx, c.Commit)
	if err != nil {
		return err
	}

	plan, err := c.Load(ctx, pull, tag)
	if err != nil {
		return err
	}

	files, err := c.restoreFiles(ctx, plan)
	if err != nil {
		return err
	}

	if err = c.promote(ctx, plan); err != nil {
		return err
	}

	return c.Forge.Finish(ctx, tag, c.Commit, notes, files)
}

func (c Cycle) save(ctx context.Context, plan Manifest) (string, error) {
	raw, err := json.Marshal(plan)
	if err != nil {
		return "", fmt.Errorf("encode manifest: %w", err)
	}

	hash, err := c.Store.Put(ctx, planRepo, candidatePrefix+c.Commit, raw)
	if err != nil {
		return "", err
	}

	if err = c.retire(ctx, plan.Source); err != nil {
		return "", err
	}

	return hash, c.attest(ctx, hash)
}

func (c Cycle) matches(plan Manifest, source Source, tag string) bool {
	return plan.Source == source && source.Tree == c.Tree &&
		slices.Equal(plan.Checks, c.requiredChecks()) && plan.Version == tag && ValidTag(tag) &&
		c.Environment != "" && plan.Environment == c.Environment &&
		sameNames(plan.Images, c.Images) && sameNames(plan.Files, c.Files) &&
		len(c.Images)+len(c.Files) > 0
}

func (c Cycle) requiredChecks() []string {
	names := []string{checkLint, checkUnit, "artifact-test"}
	if len(c.Images) > 0 {
		names = append(names, "consumer-smoke")
	}

	return names
}

func (c Cycle) revision(ctx context.Context) (Source, error) {
	const retries = 5

	const delay = 2 * time.Second

	// Creating a branch can deliver the push before the GitHub PR is visible.
	for range retries {
		src, err := c.Forge.Candidate(ctx, c.Commit)
		if err == nil && src.Tree == c.Tree {
			return src, nil
		}

		if err != nil && !errors.Is(err, errUnverified) {
			return Source{}, err
		}

		select {
		case <-ctx.Done():
			return Source{}, fmt.Errorf("wait for release PR: %w", ctx.Err())
		case <-time.After(delay):
		}
	}

	return Source{}, errUnverified
}

// Require the same immutable candidate tags before and after consumer smoke.
func (c Cycle) snapshot(ctx context.Context) error {
	images := make(map[string]string, len(c.Images))
	for _, name := range c.Images {
		hash, err := c.Store.Resolve(ctx, name, candidatePrefix+c.Commit)
		if err != nil || !validDigest(hash) {
			return errors.Join(errPlan, err)
		}

		images[name] = hash
	}

	data, err := json.Marshal(images)
	if err != nil {
		return fmt.Errorf("encode image snapshot: %w", err)
	}

	if err = os.WriteFile(snapshotPath, data, assetMode); err != nil {
		return fmt.Errorf("save image snapshot: %w", err)
	}

	return nil
}

func verifiedSnapshot(images map[string]string) bool {
	if len(images) == 0 {
		return true
	}

	var observed map[string]string

	raw, err := os.ReadFile(snapshotPath)

	return err == nil && json.Unmarshal(raw, &observed) == nil && maps.Equal(observed, images)
}

func (c Cycle) collectArtifacts(ctx context.Context, plan *Manifest) error {
	ref := candidatePrefix + c.Commit

	for _, image := range c.Images {
		hash, err := c.Store.Resolve(ctx, image, ref)
		if err != nil || !validDigest(hash) {
			return errors.Join(errPlan, err)
		}

		if err := c.Store.VerifyImage(ctx, image, hash); err != nil {
			return err
		}

		plan.Images[image] = hash
	}

	for _, path := range c.Files {
		file, err := c.capture(ctx, path, ref)
		if err != nil {
			return err
		}

		plan.Files[path] = file
	}

	return nil
}

func (c Cycle) capture(ctx context.Context, path, ref string) (File, error) {
	if !filepath.IsLocal(path) {
		return File{}, errInput
	}

	file, err := os.OpenInRoot(".", path)
	if err != nil {
		return File{}, fmt.Errorf("open artifact: %w", err)
	}

	hash := sha256.New()
	_, copyErr := io.Copy(hash, file)

	if err = errors.Join(copyErr, file.Close()); err != nil {
		return File{}, fmt.Errorf("hash artifact: %w", err)
	}

	desc, err := c.Store.PushFile(ctx, fileRepo(path), ref, path)

	return File{Digest: desc, SHA256: hex.EncodeToString(hash.Sum(nil))}, err
}

func (c Cycle) attest(ctx context.Context, hash string) error {
	if !validDigest(hash) {
		return errPlan
	}

	request := map[string]string{"context": planStatus, "state": successState, "description": hash}

	return c.Forge.Do(ctx, http.MethodPost, "/statuses/"+c.Commit, request, nil)
}

func (c Cycle) checkStatus(ctx context.Context, sha, hash string) error {
	type status struct {
		Creator                     struct{ Login string }
		Context, State, Description string
	}

	items, err := githubList[status](ctx, c.Forge, "/commits/"+sha+"/statuses")
	if err != nil {
		return err
	}

	for _, item := range items {
		if item.Context == planStatus {
			if c.Owner != "" && strings.EqualFold(item.Creator.Login, c.Owner) &&
				item.State == successState && item.Description == hash {
				return nil
			}

			break
		}
	}

	return errPlan
}

func (c Cycle) restoreFiles(ctx context.Context, plan Manifest) (map[string]string, error) {
	const private = 0o700

	if err := os.MkdirAll(workDir, private); err != nil {
		return nil, fmt.Errorf("prepare assets: %w", err)
	}

	files := make(map[string]string, len(plan.Files))
	for path, asset := range plan.Files {
		local := filepath.Join(workDir, filepath.Base(path))
		if !filepath.IsLocal(path) || files[local] != "" || !validDigest(asset.Digest) {
			return nil, errPlan
		}

		if err := c.Store.PullFile(ctx, fileRepo(path), asset.Digest, local, asset.SHA256); err != nil {
			return nil, err
		}

		files[local] = asset.SHA256
	}

	return files, nil
}

func (c Cycle) promote(ctx context.Context, plan Manifest) error {
	for name, hash := range plan.Images {
		if !validDigest(hash) {
			return errPlan
		}

		actual, err := c.Public.Resolve(ctx, name, plan.Version)
		if err != nil || (actual != "" && actual != hash) {
			return errors.Join(errConflict, err)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(plan.Images)) {
		hash := plan.Images[name]
		if err := c.Store.Promote(ctx, c.Public, name, hash, plan.Version); err != nil {
			return err
		}

		if err := c.Public.VerifyImage(ctx, name, hash); err != nil {
			return err
		}
	}

	return nil
}
