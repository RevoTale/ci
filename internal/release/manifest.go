package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	assetDir        = workDir + "/assets"
)

var errPlan = errors.New("release manifest missing, stale or inconsistent")

// Cycle is read from the protected workflow. Repository names are relative to
// their configured registry prefixes. File paths are explicit, never globs.
type Cycle struct {
	Forge                            *GitHub
	Store, Public, Reader            *Registry
	Commit, Tree, Environment, Owner string
	ImagePlatform                    imagePlatform
	Images, Files                    []string
}

// Manifest is the immutable approval boundary. The release tag never selects inputs.
type Manifest struct {
	Images        map[string]string `json:"images"`
	Files         map[string]File   `json:"files"`
	Version       string            `json:"version"`
	Environment   string            `json:"environment"`
	ImagePlatform imagePlatform     `json:"imagePlatform,omitempty"`
	Source        Source            `json:"source"`
	Checks        []string          `json:"checks"`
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

// Seal runs only after artifact and consumer tests have succeeded.
func (c Cycle) Seal(ctx context.Context, tag string) (string, error) {
	// A consumer workflow can accidentally omit a dependency. Only attest checks
	// recorded for this repository, source tree, environment and platform.
	for _, name := range []string{checkLint, checkUnit} {
		record, err := checkResult(c.Forge.Repo, c.Tree, c.Environment, name)
		if err != nil || !record.cached(ctx, c.Store) {
			return "", fmt.Errorf("verify protected %s result: %w", name, errUnverified)
		}
	}

	source, err := c.revision(ctx)
	if err != nil {
		return "", err
	}

	plan := Manifest{Source: source, Checks: c.requiredChecks(), Version: tag, Environment: c.Environment,
		Images: make(map[string]string), Files: make(map[string]File), ImagePlatform: c.ImagePlatform}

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

	if err = c.Forge.candidateStatus(ctx, pull.Source.HeadSHA, c.Owner, hash, pull.MergedAt); err != nil {
		return plan, err
	}

	return c.verifiedPlan(ctx, hash, pull.Source, tag)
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

	if err = c.Store.checkSources(ctx, plan); err != nil {
		return err
	}

	if c.Forge.proposal != nil {
		return c.Forge.proposeTag(ctx, pull, plan.Source, c.Commit, plan.Version)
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

	return c.publishArtifacts(ctx, plan, notes)
}

func (c Cycle) publishArtifacts(ctx context.Context, plan Manifest, notes string) error {
	files, err := c.restoreFiles(ctx, plan)
	if err != nil {
		return err
	}

	if len(plan.Images) > 0 {
		if err = c.Forge.checkRelease(ctx, plan.Version, c.Commit, notes, files); err != nil {
			return err
		}

		if err = c.promote(ctx, plan); err != nil {
			return err
		}
	}

	return c.Forge.Finish(ctx, plan.Version, c.Commit, notes, files)
}

func (c Cycle) verifiedPlan(ctx context.Context, hash string, source Source, tag string) (Manifest, error) {
	plan, err := readPlan(ctx, c.Store, hash)
	if err != nil || !c.matches(plan, source, tag) {
		return Manifest{}, errors.Join(errPlan, err)
	}

	return plan, nil
}

func readPlan(ctx context.Context, store candidateStore, hash string) (Manifest, error) {
	var plan Manifest

	raw, err := store.Get(ctx, planRepo, hash)
	if err != nil {
		return plan, fmt.Errorf("read release manifest: %w", err)
	}

	if err = json.Unmarshal(raw, &plan); err != nil {
		return Manifest{}, fmt.Errorf("decode release manifest: %w", err)
	}

	return plan, nil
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

	if c.Forge.actions {
		return hash, writeApproval(os.Stdout, hash)
	}

	return hash, c.report(ctx, successState, hash)
}

func (c Cycle) matches(plan Manifest, source Source, tag string) bool {
	return plan.Source == source && source.Tree == c.Tree &&
		slices.Equal(plan.Checks, c.requiredChecks()) && plan.Version == tag && ValidTag(tag) &&
		c.Environment != "" && plan.Environment == c.Environment && c.matchesArtifacts(plan)
}

func (c Cycle) matchesArtifacts(plan Manifest) bool {
	return len(c.Images)+len(c.Files) > 0 && plan.ImagePlatform == c.ImagePlatform &&
		sameNames(plan.Images, c.Images) && sameNames(plan.Files, c.Files)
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

	tag, _, err := releaseNotes()
	if err != nil {
		return err
	}

	data, err := json.Marshal(images)
	if err != nil {
		return fmt.Errorf("encode image snapshot: %w", err)
	}

	if err = os.WriteFile(snapshotPath, data, assetMode); err != nil {
		return fmt.Errorf("save image snapshot: %w", err)
	}

	return writeBuildEnv(tag, nil)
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
	for _, image := range c.Images {
		build := c.buildFor(image, plan.Version, plan.Source)

		hash, err := build.verified(ctx, c.Store)
		if err != nil || !validDigest(hash) {
			return errors.Join(errPlan, err)
		}

		if err := c.Store.VerifyImage(ctx, image, hash, plan.ImagePlatform); err != nil {
			return err
		}

		plan.Images[image] = hash
	}

	if len(c.Files) > 0 {
		return c.collectFiles(ctx, plan)
	}

	return nil
}

func (c Cycle) report(ctx context.Context, state, description string) error {
	target := os.Getenv("CI_PIPELINE_URL") + "/" + os.Getenv("CI_WORKFLOW_NUMBER")
	if c.Forge.actions || !trustedTarget(target) || (state == successState && !validDigest(description)) {
		return errPlan
	}

	request := map[string]string{"context": planStatus, "state": state, "description": description, "target_url": target}

	return c.Forge.Do(ctx, http.MethodPost, "/statuses/"+c.Commit, request, nil)
}

func (c Cycle) restoreFiles(ctx context.Context, plan Manifest) (map[string]string, error) {
	if err := prepareWorkspace(); err != nil {
		return nil, err
	}

	if err := prepareDir(assetDir); err != nil {
		return nil, err
	}

	files := make(map[string]string, len(plan.Files))
	for path, asset := range plan.Files {
		local := filepath.Join(assetDir, filepath.Base(path))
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

func (c Cycle) checkDestinations(ctx context.Context, plan Manifest) error {
	for name, hash := range plan.Images {
		if !validDigest(hash) {
			return errPlan
		}

		actual, err := c.Public.Resolve(ctx, name, plan.Version)
		if err != nil || (actual != "" && actual != hash) {
			return errors.Join(errConflict, err)
		}

		if actual == "" {
			if err := c.Store.checkSource(ctx, name, hash); err != nil {
				return err
			}
		}
	}

	return nil
}

func (c Cycle) promote(ctx context.Context, plan Manifest) error {
	if err := c.checkDestinations(ctx, plan); err != nil {
		return err
	}

	for _, name := range slices.Sorted(maps.Keys(plan.Images)) {
		hash := plan.Images[name]
		if err := c.Store.Promote(ctx, c.Public, name, hash, plan.Version); err != nil {
			return err
		}

		if err := c.Reader.verifyRelease(ctx, name, plan.Version, hash, plan.ImagePlatform); err != nil {
			return err
		}
	}

	return nil
}
