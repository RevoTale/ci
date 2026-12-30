package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	retiredImage = "base"
	retiredHash  = "sha256:" + githubHash
	retiredFile  = assetPrefix + "cli"
	middleHead   = "0bf97d9d3a17be41159ccf1f4f3dd9e6425b2f40"
)

type retirement struct {
	tags    map[string]string
	sources map[string]Source
	failAt  string
	moved   []string
}

func newRetirement(prior Source) *retirement {
	prior.HeadSHA = merge

	return &retirement{
		tags:    map[string]string{candidatePrefix + merge: retiredHash},
		sources: map[string]Source{retiredHash: prior},
	}
}

func (r *retirement) Resolve(_ context.Context, repo, tag string) (string, error) {
	if repo != planRepo {
		return "", errInput
	}

	return r.tags[tag], nil
}

func (r *retirement) Get(_ context.Context, repo, hash string) ([]byte, error) {
	source, ok := r.sources[hash]
	if repo != planRepo || !ok {
		return nil, errInput
	}

	data, err := json.Marshal(Manifest{
		Source: source,
		Images: map[string]string{retiredImage: retiredHash},
		Files:  map[string]File{"bin/cli": {Digest: retiredHash}},
	})
	if err != nil {
		return nil, fmt.Errorf("encode prior release fixture: %w", err)
	}

	return data, nil
}

func (r *retirement) Archive(_ context.Context, repo, hash, old, obsolete string) error {
	sha := strings.TrimPrefix(old, candidatePrefix)
	if r.tags[old] == "" || obsolete != obsoletePrefix+sha {
		return errInput
	}

	if repo == planRepo {
		if r.tags[old] != hash {
			return errInput
		}

		r.tags[obsolete] = hash
		delete(r.tags, old)
	} else if hash != retiredHash {
		return errInput
	}

	if r.failAt == sha && repo == retiredFile {
		return context.DeadlineExceeded
	}

	if !slices.Contains(r.moved, repo) {
		r.moved = append(r.moved, repo)
	}

	return nil
}

func retirementFixture(t *testing.T, history ...githubExchange) *GitHub {
	t.Helper()

	return githubFixture(t, slices.Concat(history, retirementChecks())...)
}

func retirementChecks() []githubExchange {
	return []githubExchange{
		prepareHead(testBase, later),
		githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`),
		prepareHead(testBase, later),
		githubGet("/compare/"+later+"..."+head,
			`{"status":"ahead","merge_base_commit":{"sha":"`+later+`"}}`),
		githubGet("/git/commits/"+head, `{"sha":"`+head+`","tree":{"sha":"`+githubTree+`"}}`),
	}
}

func middleCommit() githubExchange {
	return githubGet("/git/commits/"+middleHead, `{"message":"🎉 Release 0.1.10","tree":{"sha":"`+githubTree+
		`"},"parents":[{"sha":"`+later+`"},{"sha":"`+merge+`"}]}`)
}

func firstCommit() githubExchange {
	return githubGet("/git/commits/"+merge, `{"message":"🎉 Release 0.1.9","tree":{"sha":"`+githubTree+`"}}`)
}

func TestRetireRetryAcrossUnsealedRevision(t *testing.T) {
	t.Parallel()

	current := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head, Tree: githubTree}
	store := newRetirement(current)
	store.failAt = merge

	run := func() error {
		client := retirementFixture(t, middleCommit(), firstCommit())

		return client.retirePrevious(t.Context(), store, current, later, middleHead)
	}

	if err := run(); !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(store.moved, []string{retiredImage}) {
		t.Fatalf("manifest must remain available: %v, %v", store.moved, err)
	}

	store.failAt = ""

	if err := run(); err != nil || !slices.Equal(store.moved, []string{retiredImage, retiredFile, planRepo}) {
		t.Fatalf("retry failed: %v, %v", store.moved, err)
	}

	if err := githubFixture(t, middleCommit()).retirePrevious(t.Context(), store, current, later, middleHead); err != nil {
		t.Fatal(err)
	}
}

func TestRetireInterruptedSeal(t *testing.T) {
	t.Parallel()

	current := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head, Tree: githubTree}
	store := newRetirement(current)
	middle := current
	middle.HeadSHA = middleHead
	hash := "sha256:" + strings.Repeat("a", 64)
	store.sources[hash], store.tags[candidatePrefix+middleHead] = middle, hash
	store.failAt = middleHead

	history := append([]githubExchange{middleCommit(), firstCommit()}, retirementChecks()...)
	client := retirementFixture(t, history...)

	err := client.retirePrevious(t.Context(), store, current, later, middleHead)
	if !errors.Is(err, context.DeadlineExceeded) || store.tags[obsoletePrefix+merge] != retiredHash {
		t.Fatalf("expected the oldest manifest to be archived first: %v, %v", store.tags, err)
	}

	store.failAt = ""
	client = retirementFixture(t, middleCommit())

	err = client.retirePrevious(t.Context(), store, current, later, middleHead)
	if err != nil || store.tags[obsoletePrefix+middleHead] != hash {
		t.Fatalf("failed to resume retirement: %v, %v", store.tags, err)
	}
}

func TestRetireIgnoresAnotherPull(t *testing.T) {
	t.Parallel()

	current := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head, Tree: githubTree}
	prior := current
	prior.Number--
	store := newRetirement(prior)

	if err := githubFixture(t, middleCommit()).retirePrevious(t.Context(), store, current, later, middleHead); err != nil {
		t.Fatal(err)
	}

	if len(store.moved) > 0 {
		t.Fatal("retired a different PR")
	}
}

func TestRetireFirstRevision(t *testing.T) {
	t.Parallel()

	cycle, _ := sealedCycle(t)
	cycle.Commit = head
	first := githubGet("/git/commits/"+head,
		`{"message":"🎉 Release 0.1.9","tree":{"sha":"`+githubTree+`"},"parents":[{"sha":"`+later+`"}]}`)
	cycle.Forge = githubFixture(t, append(retirementChecks()[1:], first)...)

	if err := cycle.retire(t.Context(), githubTag); err != nil {
		t.Fatal(err)
	}
}

func TestRetireNeedsMatchingSeal(t *testing.T) {
	t.Parallel()

	cycle, _ := sealedCycle(t)
	cycle.Commit = head

	// Neither a missing seal nor a different version may start the history walk.
	cycle.Forge = githubFixture(t, retirementChecks()[1:]...)
	if err := cycle.retire(t.Context(), "v1.2.3"); !errors.Is(err, errPlan) {
		t.Fatalf("retired against another version: %v", err)
	}

	cycle, _ = fileCycle(t)
	cycle.Commit = head
	cycle.Forge = githubFixture(t, retirementChecks()[1:]...)

	if err := cycle.retire(t.Context(), githubTag); !errors.Is(err, errPlan) {
		t.Fatalf("retired before sealing: %v", err)
	}
}
