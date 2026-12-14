package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
)

const (
	retiredImage = "base"
	retiredHash  = "sha256:" + githubHash
	retiredFile  = assetPrefix + "cli"
)

type retirement struct {
	moved  []string
	source Source
	fail   bool
}

func (r *retirement) Resolve(_ context.Context, repo, tag string) (string, error) {
	if repo != planRepo || tag != candidatePrefix+merge {
		return "", errInput
	}

	if r.source.Number == 0 || slices.Contains(r.moved, planRepo) {
		return "", nil
	}

	return retiredHash, nil
}

func (r *retirement) Get(_ context.Context, repo, hash string) ([]byte, error) {
	if repo != planRepo || hash != retiredHash {
		return nil, errInput
	}

	data, err := json.Marshal(Manifest{
		Source: r.source,
		Images: map[string]string{retiredImage: retiredHash},
		Files:  map[string]File{"bin/cli": {Digest: retiredHash}},
	})
	if err != nil {
		return nil, fmt.Errorf("encode prior release fixture: %w", err)
	}

	return data, nil
}

func (r *retirement) Archive(_ context.Context, repo, hash, old, obsolete string) error {
	if old != candidatePrefix+merge || obsolete != "obsolete-"+merge || hash != retiredHash {
		return errInput
	}

	if r.fail && repo == retiredFile {
		return context.DeadlineExceeded
	}

	if !slices.Contains(r.moved, repo) {
		r.moved = append(r.moved, repo)
	}

	return nil
}

func retirementFixture(t *testing.T) *GitHub {
	t.Helper()

	return githubFixture(t,
		githubGet("/git/commits/"+merge, `{"message":"🎉 Release 0.1.9","tree":{"sha":"`+githubTree+`"}}`),
		prepareHead(testBase, later),
		githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`),
		prepareHead(testBase, later),
		githubGet("/compare/"+later+"..."+head,
			`{"status":"ahead","merge_base_commit":{"sha":"`+later+`"}}`),
		githubGet("/git/commits/"+head, `{"sha":"`+head+`","tree":{"sha":"`+githubTree+`"}}`),
	)
}

func TestRetireRetry(t *testing.T) {
	t.Parallel()

	current := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head, Tree: githubTree}
	store := &retirement{source: current, fail: true}
	store.source.HeadSHA = merge

	run := func() error {
		return retirementFixture(t).retirePrevious(t.Context(), store, current, later, merge)
	}

	if err := run(); !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(store.moved, []string{retiredImage}) {
		t.Fatalf("manifest must remain available: %v, %v", store.moved, err)
	}

	store.fail = false

	if err := run(); err != nil || !slices.Equal(store.moved, []string{retiredImage, retiredFile, planRepo}) {
		t.Fatalf("retry failed: %v, %v", store.moved, err)
	}

	if err := githubFixture(t).retirePrevious(t.Context(), store, current, later, merge); err != nil {
		t.Fatal(err)
	}
}

func TestRetireIgnoresAnotherPull(t *testing.T) {
	t.Parallel()

	current := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head, Tree: githubTree}
	store := &retirement{source: current}
	store.source.HeadSHA = merge
	store.source.Number++

	if err := githubFixture(t).retirePrevious(t.Context(), store, current, later, merge); err != nil {
		t.Fatal(err)
	}

	if len(store.moved) > 0 {
		t.Fatal("retired a different PR")
	}
}

func TestRetireFirstRevision(t *testing.T) {
	t.Parallel()

	current := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head, Tree: githubTree}
	client := githubFixture(t, githubGet("/git/commits/"+head,
		`{"message":"🎉 Release 0.1.9","tree":{"sha":"`+githubTree+`"},"parents":[{"sha":"`+later+`"}]}`))
	cycle := Cycle{Forge: client, Commit: head, Tree: githubTree}

	if err := cycle.retire(t.Context(), current); err != nil {
		t.Fatal(err)
	}
}
