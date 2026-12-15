package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"

	"github.com/RevoTale/ci/internal/candidate"
)

// Include the tested tree, workflow and pinned images via Source. Changing the
// declared runner environment or release version invalidates the result too.
type imageBuild struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Environment string `json:"environment"`
	Source      Source `json:"source"`
}

type buildStore interface {
	Resolve(ctx context.Context, repo, tag string) (string, error)
	Get(ctx context.Context, repo, ref string) ([]byte, error)
	VerifyImage(ctx context.Context, repo, hash string) error
	publishLayout(ctx context.Context, build imageBuild, path string) (string, error)
}

func (c Cycle) imageStep(ctx context.Context, step, image string) error {
	if !slices.Contains(c.Images, image) || c.Environment == "" {
		return errInput
	}

	source, err := c.revision(ctx)
	if err != nil {
		return err
	}

	tag, _, err := releaseNotes()
	if err != nil {
		return err
	}

	build := imageBuild{Name: image, Version: tag, Environment: c.Environment, Source: source}

	if step == preflightStep {
		return build.preflight(ctx, c.Store)
	}

	return build.stage(ctx, c.Store)
}

func (b imageBuild) record(hash string) (checkRecord, error) {
	data, err := json.Marshal(struct {
		Digest   string     `json:"digest"`
		Check    string     `json:"check"`
		Platform string     `json:"platform"`
		Build    imageBuild `json:"build"`
	}{hash, "artifact-test+release-v1", runtime.GOOS + "/" + runtime.GOARCH, b})
	if err != nil {
		return checkRecord{}, fmt.Errorf("encode image build: %w", err)
	}

	return checkRecord{tag: fmt.Sprintf("%x", sha256.Sum256(data)), data: data, name: b.Name}, nil
}

// Only an absent tag is a miss. Never rebuild over an unverified candidate.
func (b imageBuild) verified(ctx context.Context, store buildStore) (string, error) {
	hash, err := store.Resolve(ctx, b.Name, candidatePrefix+b.Source.HeadSHA)
	if err != nil {
		return "", fmt.Errorf("resolve candidate: %w", err)
	}

	if hash == "" {
		// A sealed candidate cannot be repaired by rebuilding a lost image.
		sealed, lookupErr := store.Resolve(ctx, planRepo, candidatePrefix+b.Source.HeadSHA)
		if lookupErr != nil || sealed != "" {
			return "", errors.Join(errPlan, lookupErr)
		}

		return "", nil
	}

	if !validDigest(hash) {
		return "", errOCI
	}

	result, err := b.record(hash)
	if err != nil {
		return "", err
	}

	raw, err := store.Get(ctx, checkRepository, result.tag)
	if err != nil || !bytes.Equal(result.data, raw) {
		return "", fmt.Errorf("verify prior artifact test for %s: %w", b.Name, errors.Join(errPlan, err))
	}

	return hash, nil
}

func (b imageBuild) preflight(ctx context.Context, store buildStore) error {
	hash, err := b.verified(ctx, store)
	if err != nil {
		return err
	}

	if hash != "" {
		if err = store.VerifyImage(ctx, b.Name, hash); err != nil {
			return fmt.Errorf("verify candidate: %w", err)
		}
	}

	if err = candidate.Write(b.Name, hash); err != nil {
		return fmt.Errorf("plan candidate: %w", err)
	}

	return nil
}

// A decision in the workspace is never enough to authorize reuse. Re-read
// the protected record and fail if the tag changed or disappeared meanwhile.
func (b imageBuild) stage(ctx context.Context, store buildStore) error {
	expected, err := candidate.Read(b.Name)
	if err != nil {
		return fmt.Errorf("stage candidate: %w", err)
	}

	actual, err := b.verified(ctx, store)
	if err != nil {
		return err
	}

	if expected != actual {
		return errOCITag
	}

	if actual != "" {
		return nil
	}

	hash, err := store.publishLayout(ctx, b, ".uci/layout")
	if err != nil {
		return err
	}

	if err = store.VerifyImage(ctx, b.Name, hash); err != nil {
		return fmt.Errorf("check staged image: %w", err)
	}

	return nil
}
