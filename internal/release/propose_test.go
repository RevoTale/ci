package release

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func proposedRelease(t *testing.T, out *strings.Builder) *GitHub {
	t.Helper()

	const (
		branch = "next-release/main"
		base   = `{"tree":{"sha":"` + githubTree + `"},"parents":[{"sha":"` + merge + `"}]}`
		tip    = `{"message":"🎉 Release 0.1.10","tree":{"sha":"` + head + `"},"parents":[{"sha":"` + merge + `"}]}`
	)

	history := base64.StdEncoding.EncodeToString([]byte("# Changelog\n\n## [0.1.9](url)\n"))
	client := githubFixture(t, prepareHead(testBase, later),
		githubGet("/contents/CHANGELOG.md", `{"content":"`+history+`"}`), githubRef(merge),
		githubGet("/git/commits/"+later, base), githubGet("/commits/"+later+"/pulls", "[]"),
		prepareHead(branch, head),
		githubGet("/compare/"+later+"..."+head, `{"status":"diverged","files":[{"filename":"CHANGELOG.md"}]}`),
		githubGet("/git/commits/"+later, base),
		githubExchange{http.MethodPost, testGitTrees, `{"sha":"` + githubTree + `"}`},
		githubGet("/git/commits/"+head, tip),
		githubExchange{http.MethodPost, "/git/commits", `{"sha":"` + githubTree + `"}`},
		prepareHead(testBase, later))
	client.actions, client.proposal = true, out

	return client
}

// Model the old ready-release-go draft. Only create Git objects. The mock
// rejects any request to update a ref, create a tag or change the PR.
func TestProposeCumulativeDraft(t *testing.T) {
	t.Parallel()

	var out strings.Builder

	client := proposedRelease(t, &out)
	if err := client.Prepare(t.Context(), later); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"v0.1.10", later, head, "PATCH repos/RevoTale/ci/git/refs/heads/next-release/main",
		"-F force=false -f sha=" + githubTree} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %s in %s", want, out.String())
		}
	}
}

func TestProposeFirstAndExistingBranch(t *testing.T) {
	t.Parallel()

	for old, want := range map[string]string{
		"": "-f ref=refs/heads/next-release/main -f sha=" + head, head: "Already prepared",
	} {
		var out strings.Builder

		g := &GitHub{Base: testBase, proposal: &out}
		err := g.proposeBranch(proposal{tag: githubTag, base: later}, old, head)

		if err != nil || !strings.Contains(out.String(), want) {
			t.Fatalf("branch %q: %s (%v)", old, out.String(), err)
		}
	}
}

func approvedRun(t *testing.T, hash string, current githubExchange, out *strings.Builder) *GitHub {
	t.Helper()

	steps := cycleMerge(hash)[:3]
	ready := strings.Replace(readyData, statusDigest, hash, 1)
	steps = append(steps, workflowRuns(runData), attemptJobs(1, ready), current)
	forge := githubFixture(t, steps...)
	forge.actions, forge.proposal = true, out

	return forge
}

func TestProposeExactTagAndRetry(t *testing.T) {
	t.Chdir(t.TempDir())
	writeCycleNotes(t)

	cycle, hash := sealedCycle(t)

	for _, test := range []struct {
		err     error
		current githubExchange
		push    bool
	}{
		{nil, githubGet(githubRefPath, ""), true},
		{nil, githubRef(merge), false},
		{errConflict, githubRef(later), false},
	} {
		var out strings.Builder

		cycle.Forge = approvedRun(t, hash, test.current, &out)

		err := cycle.Main(t.Context())
		if !errors.Is(err, test.err) {
			t.Fatalf("existing tag %q: %v", test.current.response, err)
		}

		if test.push && !strings.Contains(out.String(), "git push origin "+merge+":refs/tags/"+githubTag) ||
			!test.push && out.Len() != 0 {
			t.Fatalf("unexpected tag proposal: %s", out.String())
		}
	}
}
