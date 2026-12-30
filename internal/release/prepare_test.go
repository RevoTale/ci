package release

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
)

const testGitTrees = "/git/trees"

func TestVersion(t *testing.T) {
	t.Parallel()

	const published = "# Changelog\n\n## [0.1.9](https://github.com/RevoTale/ci/releases/tag/v0.1.9) - 2026-11-14\n"

	tag, err := Version(published)
	if err != nil || tag != githubTag {
		t.Fatalf("version = %q, %v", tag, err)
	}

	for _, prefix := range []string{"## [0.1.10-rc.1](x)", "## [0.1.10/other](x)", "## [unreleased]"} {
		if _, err := Version(prefix + "\n" + published); !errors.Is(err, errHistory) {
			t.Errorf("accepted %q before previous release", prefix)
		}
	}
}

func TestLabelsAcrossMerges(t *testing.T) {
	t.Parallel()

	var changes changeSet

	checkBump(t, changes, "v0.0.0", "v0.1.0")
	checkBump(t, changes, githubTag, "v0.1.10")

	for _, item := range []struct{ label, want string }{
		{"feature", "v0.2.0"},
		{"bug", "v0.2.0"},
		{"breaking", "v1.0.0"},
		{"refactor", "v1.0.0"},
	} {
		pull := githubPull{Number: 18, Title: "docs\n## [99.0.0](x)"}
		pull.Labels = []struct{ Name string }{{item.label}}
		changes.add(testRepo, pull)
		checkBump(t, changes, githubTag, item.want)
	}

	if len(changes.lines) != 4 || strings.Contains(changes.lines[0], "\n") {
		t.Fatalf("unexpected release notes: %q", changes.lines)
	}
}

func checkBump(t *testing.T, changes changeSet, previous, want string) {
	t.Helper()

	got, err := changes.next(previous)
	if err != nil || got != want {
		t.Errorf("next version after %s = %q, %v, want %q", previous, got, err, want)
	}
}

func prepareHead(branch, sha string) githubExchange {
	return githubGet("/git/ref/heads/"+branch,
		`{"ref":"refs/heads/`+branch+`","object":{"type":"commit","sha":"`+sha+`"}}`)
}

func TestMovedMainStopsPreparation(t *testing.T) {
	t.Parallel()

	client := githubFixture(t, prepareHead(testBase, later))
	if err := client.Prepare(t.Context(), merge); !errors.Is(err, errMoved) {
		t.Fatalf("expected stale base, got %v", err)
	}
}

func TestUnexpectedReleaseBranch(t *testing.T) {
	t.Parallel()

	client := githubFixture(t, githubGet("/compare/"+later+"..."+head,
		`{"status":"diverged","files":[{"filename":"cmd/main.go"}]}`))

	if _, err := client.parents(t.Context(), later, head); !errors.Is(err, errUnexpectedBranch) {
		t.Fatalf("expected unrecognized branch, got %v", err)
	}
}

func TestRecoverReleaseDraft(t *testing.T) {
	t.Parallel()

	const branch = "next-release/main"

	plan := proposal{tag: "v0.1.10", section: "release notes"}

	client := githubFixture(t,
		githubGet("/pulls", "[]"),
		prepareHead(branch, head),
		githubExchange{http.MethodPost, "/pulls", "{}"},
		githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`),
		prepareHead(branch, head),
		githubExchange{http.MethodPatch, "/pulls/15", "{}"},
	)

	for range 2 {
		if err := client.openDraft(t.Context(), plan, head); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPrepareRetryKeepsMatchingCommit(t *testing.T) {
	t.Parallel()

	const (
		branch     = "next-release/main"
		mainCommit = `{"tree":{"sha":"` + githubTree + `"},"parents":[{"sha":"` + merge + `"}]}`
		same       = `{"tree":{"sha":"` + githubTree + `"},"parents":[{"sha":"` + later + `"}]}`
	)

	history := base64.StdEncoding.EncodeToString([]byte("# Changelog\n\n## [0.1.9](url)\n"))
	client := githubFixture(t, prepareHead(testBase, later),
		githubGet("/contents/CHANGELOG.md", `{"content":"`+history+`"}`), githubRef(merge),
		githubGet("/git/commits/"+later, mainCommit), githubGet("/commits/"+later+"/pulls", "[]"),
		prepareHead(branch, head),
		githubGet("/compare/"+later+"..."+head, `{"status":"ahead","files":[{"filename":"CHANGELOG.md"}]}`),
		githubGet("/git/commits/"+later, mainCommit),
		githubExchange{http.MethodPost, testGitTrees, `{"sha":"` + githubTree + `"}`},
		githubGet("/git/commits/"+head, same),
		githubGet("/pulls", "["+strings.ReplaceAll(githubClosed, head, merge)+"]"), prepareHead(testBase, later),
		githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`), prepareHead(branch, head),
		githubExchange{http.MethodPatch, "/pulls/15", "{}"},
	)

	if err := client.Prepare(t.Context(), later); err != nil {
		t.Fatal(err)
	}

	mock, ok := client.transport.(*githubTransport)
	if !ok || strings.Join(mock.pullStates, ",") != "closed,open" {
		t.Fatal("retry must exclude closed releases before updating the open PR")
	}
}

func TestClosedReleaseCannotPassItsStatusToAnotherPR(t *testing.T) {
	t.Parallel()

	plan := proposal{base: later, tag: githubTag}
	closed := githubPullJSON + `,"state":"closed","merged":false}`
	client := githubFixture(t,
		githubGet("/compare/"+later+"..."+head, `{"status":"ahead","files":[{"filename":"CHANGELOG.md"}]}`),
		cycleCommit(later),
		githubExchange{http.MethodPost, testGitTrees, `{"sha":"` + githubTree + `"}`},
		githubGet("/git/commits/"+head, `{"tree":{"sha":"`+githubTree+`"},"parents":[{"sha":"`+later+`"}]}`),
		githubGet("/pulls", "["+closed+"]"),
	)

	_, err := client.updateBranch(t.Context(), plan, head)
	if !errors.Is(err, errUnexpectedBranch) || !strings.Contains(err.Error(), "#15") {
		t.Fatalf("expected recovery instructions for the closed PR, got %v", err)
	}
}
