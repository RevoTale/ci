package release

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type candidateStore interface {
	Resolve(ctx context.Context, repo, tag string) (string, error)
	Get(ctx context.Context, repo, digest string) ([]byte, error)
	Archive(ctx context.Context, repo, digest, tag, obsolete string) error
}

const obsoletePrefix = "obsolete-"

// Prepare writes the protected base first and the previous release PR head second.
func (c Cycle) retire(ctx context.Context, current Source) error {
	if current.HeadSHA != c.Commit || current.Tree != c.Tree || !commitSHA(c.Commit) {
		return errUnverified
	}

	var tip changeCommit

	if err := c.Forge.Do(ctx, http.MethodGet, "/git/commits/"+c.Commit, nil, &tip); err != nil {
		return err
	}

	if tip.Tree.SHA != current.Tree {
		return errUnverified
	}

	old := previousHead(tip)
	if old == "" {
		return nil
	}

	return c.Forge.retirePrevious(ctx, c.Store, current, tip.Parents[0].SHA, old)
}

func previousHead(tip changeCommit) string {
	const parentCount = 2

	version, generated := strings.CutPrefix(tip.Message, releaseTitle)
	if len(tip.Parents) != parentCount || !generated || !ValidTag("v"+version) ||
		tip.Parents[0].SHA == tip.Parents[1].SHA {
		return ""
	}

	return tip.Parents[1].SHA
}

type superseded struct {
	hash string
	plan Manifest
}

func (g *GitHub) retirePrevious(ctx context.Context, store candidateStore, current Source, base, old string) error {
	pending := make([]superseded, 0)
	seen := map[string]bool{base: true, current.HeadSHA: true}

	for commitSHA(old) && !seen[old] {
		seen[old] = true

		item, next, err := g.previousCandidate(ctx, store, current, old)
		if err != nil {
			return err
		}

		if item.hash != "" {
			pending = append(pending, item)
		}

		old = next
	}

	// Archive oldest first. An archived manifest then ends the walk even after a retry.
	for _, item := range slices.Backward(pending) {
		if err := g.verifyUpdate(ctx, current, base); err != nil {
			return err
		}

		if err := archivePlan(ctx, store, item.plan, item.hash); err != nil {
			return err
		}
	}

	return nil
}

func (g *GitHub) previousCandidate(
	ctx context.Context, store candidateStore, current Source, old string,
) (superseded, string, error) {
	hash, err := store.Resolve(ctx, planRepo, candidatePrefix+old)
	if err != nil {
		return superseded{}, "", fmt.Errorf("resolve prior release manifest: %w", err)
	}

	if hash == "" {
		return g.skipUnsealed(ctx, store, old)
	}

	plan, err := priorManifest(ctx, store, hash)
	if err != nil {
		return superseded{}, "", err
	}

	prior := plan.Source
	if prior.HeadSHA != old || prior.Number != current.Number ||
		prior.Base != current.Base || prior.Repo != current.Repo {
		return superseded{}, "", nil
	}

	return g.previousCommit(ctx, old, superseded{plan: plan, hash: hash})
}

func (g *GitHub) skipUnsealed(ctx context.Context, store candidateStore, old string) (superseded, string, error) {
	archived, err := store.Resolve(ctx, planRepo, obsoletePrefix+old)
	if err != nil {
		return superseded{}, "", fmt.Errorf("resolve archived manifest: %w", err)
	}

	if archived != "" {
		return superseded{}, "", nil
	}

	// This revision failed before sealing. Follow only the bot's second parent.
	return g.previousCommit(ctx, old, superseded{})
}

func priorManifest(ctx context.Context, store candidateStore, hash string) (Manifest, error) {
	raw, err := store.Get(ctx, planRepo, hash)
	if err != nil {
		return Manifest{}, fmt.Errorf("read prior release manifest: %w", err)
	}

	var plan Manifest

	if err = json.Unmarshal(raw, &plan); err != nil {
		return Manifest{}, fmt.Errorf("decode prior release manifest: %w", err)
	}

	return plan, nil
}

func (g *GitHub) previousCommit(ctx context.Context, old string, item superseded) (superseded, string, error) {
	var commit changeCommit

	if err := g.Do(ctx, http.MethodGet, "/git/commits/"+old, nil, &commit); err != nil {
		return superseded{}, "", err
	}

	if item.hash != "" && (!commitSHA(commit.Tree.SHA) || commit.Tree.SHA != item.plan.Source.Tree ||
		!strings.HasPrefix(commit.Message, releaseTitle)) {
		return superseded{}, "", errUnverified
	}

	return item, previousHead(commit), nil
}

func (g *GitHub) verifyUpdate(ctx context.Context, current Source, base string) error {
	if err := g.checkTip(ctx, current.Base, base); err != nil {
		return err
	}

	active, err := g.Candidate(ctx, current.HeadSHA)
	if err != nil {
		return err
	}

	if active != current {
		return errUnverified
	}

	return nil
}

func archivePlan(ctx context.Context, store candidateStore, plan Manifest, hash string) error {
	old, obsolete := candidatePrefix+plan.Source.HeadSHA, obsoletePrefix+plan.Source.HeadSHA

	for repo, digest := range plan.Images {
		if err := store.Archive(ctx, repo, digest, old, obsolete); err != nil {
			return fmt.Errorf("retire image %s: %w", repo, err)
		}
	}

	for path, file := range plan.Files {
		if err := store.Archive(ctx, fileRepo(path), file.Digest, old, obsolete); err != nil {
			return fmt.Errorf("retire file %s: %w", path, err)
		}
	}

	// Keep the original manifest for retries until every referenced tag has moved.
	if err := store.Archive(ctx, planRepo, hash, old, obsolete); err != nil {
		return fmt.Errorf("retire manifest: %w", err)
	}

	return nil
}
