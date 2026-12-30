package release

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testTagRefs     = "/git/refs"
	githubTag       = "v0.1.9"
	githubTree      = "9173489dd37f4697a6a444c74865eb68f2773393"
	githubHash      = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	githubRefPath   = "/git/ref/tags/" + githubTag
	githubDraft     = `{"id":15,"draft":true,"tag_name":"v0.1.9","body":"notes"}`
	githubPublished = `{"id":15,"draft":false,"tag_name":"v0.1.9","body":"notes"}`
	githubUploaded  = `{"name":"cli","state":"uploaded","digest":"sha256:` + githubHash + `"}`
	githubPullJSON  = `{"number":15,"head":{"ref":"next-release/main","sha":"` + head +
		`","repo":{"full_name":"RevoTale/ci"}},"base":{"ref":"main","sha":"` + later +
		`","repo":{"full_name":"RevoTale/ci"}}`
	githubClosed = githubPullJSON + `,"merged":true,"state":"closed","merged_at":"2026-11-28T18:25:28Z",` +
		`"merge_commit_sha":"` + merge + `"}`
)

type githubExchange struct {
	method, path, response string
}

type githubTransport struct {
	tb          *testing.T
	draft       string
	publication string
	status      string
	pullStates  []string
	steps       []githubExchange
}

func githubFixture(t *testing.T, steps ...githubExchange) *GitHub {
	t.Helper()

	mock := &githubTransport{tb: t, steps: steps}

	t.Cleanup(func() {
		if len(mock.steps) != 0 {
			t.Errorf("unconsumed requests: %v", mock.steps)
		}
	})

	return &GitHub{Repo: testRepo, Base: testBase, Token: "fixture", transport: mock}
}

func (m *githubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	m.tb.Helper()

	path := strings.TrimPrefix(req.URL.Path, "/repos/RevoTale/ci")
	if len(m.steps) == 0 || req.Method != m.steps[0].method || path != m.steps[0].path {
		m.tb.Fatalf("unexpected %s %s", req.Method, path)
	}

	if req.Header.Get("Authorization") != "Bearer fixture" {
		m.tb.Fatal("missing GitHub authorization")
	}

	step := m.steps[0]
	m.steps = m.steps[1:]
	m.checkPullQuery(req, path)
	m.checkBody(req, path)

	code := http.StatusOK

	switch step.response {
	case "":
		code = http.StatusNotFound
	case "Bad Gateway":
		code = http.StatusBadGateway
	}

	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(step.response))}, nil
}

func (m *githubTransport) checkPullQuery(req *http.Request, path string) {
	m.tb.Helper()

	if path != "/pulls" || req.Method != http.MethodGet {
		return
	}

	query := req.URL.Query()
	if query.Get("head") != "RevoTale:next-release/main" || query.Get("base") != testBase {
		m.tb.Fatalf("wrong release branches in %s", req.URL)
	}

	m.pullStates = append(m.pullStates, query.Get("state"))
}

func (m *githubTransport) checkBody(req *http.Request, path string) {
	m.tb.Helper()

	if req.Body == nil {
		return
	}

	data, err := io.ReadAll(req.Body)
	if err != nil {
		m.tb.Fatal(err)
	}

	if err := req.Body.Close(); err != nil {
		m.tb.Fatal(err)
	}

	switch path {
	case "/statuses/" + head:
		m.status = string(data)
	case cycleReleases:
		m.draft = string(data)
	case cycleRelease:
		m.publication = string(data)
	case testTagRefs:
		if string(data) != `{"ref":"refs/tags/v0.1.9","sha":"`+merge+`"}` {
			m.tb.Errorf("wrong ref target %s", data)
		}
	case cycleAssets:
		m.checkUpload(req, data)
	}
}

func (m *githubTransport) checkUpload(req *http.Request, data []byte) {
	m.tb.Helper()

	if req.URL.Host != "uploads.github.com" || req.URL.Query().Get("name") != cycleFile || string(data) != cycleData {
		m.tb.Errorf("wrong asset upload to %s: %s", req.URL, data)
	}
}

func githubGet(path, response string) githubExchange {
	return githubExchange{method: http.MethodGet, path: path, response: response}
}

func githubRef(sha string) githubExchange {
	return githubGet(githubRefPath, `{"ref":"refs/tags/v0.1.9","object":{"type":"commit","sha":"`+sha+`"}}`)
}

func TestTagUsesActualMerge(t *testing.T) {
	t.Parallel()

	client := githubFixture(t,
		githubGet("/commits/"+merge+"/pulls", "["+githubClosed+"]"),
		githubGet("/pulls/15", githubClosed),
		githubGet("/git/commits/"+merge, `{"sha":"`+merge+`","tree":{"sha":"`+githubTree+`"}}`),
		githubGet(githubRefPath, ""),
		githubExchange{http.MethodPost, testTagRefs, "{}"},
		githubRef(merge),
		githubRef(merge),
	)

	pull, err := client.Merged(t.Context(), merge)
	if err != nil {
		t.Fatal(err)
	}

	approved := Source{Repo: client.Repo, Base: client.Base, HeadSHA: head, Number: 15, Tree: githubTree}
	for range 2 {
		if err := pull.EnsureTag(t.Context(), client, approved, merge, githubTag); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRejectUnapprovedTag(t *testing.T) {
	t.Parallel()

	source := Source{Repo: testRepo, Base: testBase, HeadSHA: head, Number: 15, Tree: githubTree}
	pull := Merge{Source: source, Merged: true, SHA: merge}

	client := githubFixture(t)
	if err := pull.EnsureTag(t.Context(), client, source, later, githubTag); !errors.Is(err, errUnverified) {
		t.Fatalf("accepted a later merge: %v", err)
	}

	for _, tag := range []string{"", "main", "v1.2", "v1.2.3/other", "v01.2.3"} {
		if err := pull.EnsureTag(t.Context(), client, source, merge, tag); !errors.Is(err, errInput) {
			t.Errorf("accepted invalid tag %s: %v", tag, err)
		}
	}

	source.Tree = later
	if err := pull.EnsureTag(t.Context(), client, source, merge, githubTag); !errors.Is(err, errUnverified) {
		t.Fatalf("accepted a different tree: %v", err)
	}
}

func TestRejectUnmergedOrForeignPR(t *testing.T) {
	t.Parallel()

	for _, pull := range []string{
		strings.Replace(githubClosed, `"merged":true`, `"merged":false`, 1),
		strings.Replace(githubClosed, testRepo, "fork/ci", 1),
		strings.Replace(githubClosed, merge, later, 1),
	} {
		client := githubFixture(t, githubGet("/commits/"+merge+"/pulls", "["+githubClosed+"]"),
			githubGet("/pulls/15", pull))

		if _, err := client.Merged(t.Context(), merge); !errors.Is(err, errUnverified) {
			t.Errorf("unexpected result: %v", err)
		}
	}
}

func TestCandidateUsesLiveBase(t *testing.T) {
	t.Parallel()

	// GitHub kept the original base.sha on #19 after the release branch advanced.
	pull := strings.Replace(githubPullJSON, later, merge, 1)
	client := githubFixture(t,
		githubGet("/pulls", "["+pull+`,"state":"open"}]`),
		prepareHead(testBase, later),
		githubGet("/compare/"+later+"..."+head, `{"status":"ahead","merge_base_commit":{"sha":"`+later+`"}}`),
		cycleCommit(head),
	)

	got, err := client.Candidate(t.Context(), head)

	want := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head, Tree: githubTree}
	if err != nil || got != want {
		t.Fatalf("candidate = %+v, %v, want %+v", got, err, want)
	}
}

func TestCandidateRejectsSupersededHead(t *testing.T) {
	t.Parallel()

	client := githubFixture(t, githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`))
	if _, err := client.Candidate(t.Context(), merge); !errors.Is(err, errUnverified) {
		t.Fatalf("accepted a different PR head: %v", err)
	}
}

func TestCandidateRejectsStaleBase(t *testing.T) {
	t.Parallel()

	for _, comparison := range []string{
		`{"status":"diverged"}`,
		`{"status":"behind"}`,
		`{"status":"identical","merge_base_commit":{"sha":"` + later + `"}}`,
		`{"status":"ahead","merge_base_commit":{"sha":"` + merge + `"}}`,
	} {
		client := githubFixture(t,
			githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`),
			prepareHead(testBase, later),
			githubGet("/compare/"+later+"..."+head, comparison),
		)

		if _, err := client.Candidate(t.Context(), head); !errors.Is(err, errUnverified) {
			t.Errorf("accepted stale candidate for %s: %v", comparison, err)
		}
	}
}

func TestFinishRelease(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), cycleFile)
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}

	client := githubFixture(t,
		githubRef(merge),
		githubGet("/releases", "[]"),
		githubExchange{http.MethodPost, "/releases", githubDraft},
		githubGet("/releases/15/assets", "[]"),
		githubExchange{http.MethodPost, "/releases/15/assets", githubUploaded},
		githubRef(merge),
		githubExchange{http.MethodPatch, "/releases/15", githubPublished},
		githubRef(merge),
		githubRef(merge),
		githubGet("/releases", "["+githubPublished+"]"),
		githubGet("/releases/15/assets", "["+githubUploaded+"]"),
		githubRef(merge),
	)

	for range 2 {
		if err := client.Finish(t.Context(), githubTag, merge, "notes", map[string]string{path: githubHash}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReleaseTargetAfterWorkflowChanges(t *testing.T) {
	t.Parallel()

	for _, actions := range []bool{true, false} {
		client := githubFixture(t,
			githubRef(merge), githubGet(cycleReleases, "[]"),
			githubExchange{http.MethodPost, cycleReleases, githubDraft},
			githubGet(cycleAssets, "[]"), githubRef(merge),
			githubExchange{http.MethodPatch, cycleRelease, githubPublished}, githubRef(merge))
		client.actions = actions

		if err := client.Finish(t.Context(), githubTag, merge, "notes", nil); err != nil {
			t.Fatal(err)
		}

		mock, ok := client.transport.(*githubTransport)
		if !ok {
			t.Fatal("missing transport")
		}

		for _, data := range []string{mock.draft, mock.publication} {
			if strings.Contains(data, "target_commitish") == actions || !actions && !strings.Contains(data, merge) {
				t.Fatalf("actions=%t, wrong release target in %s", actions, data)
			}
		}
	}
}

func TestConflictingAsset(t *testing.T) {
	t.Parallel()

	client := githubFixture(t, githubRef(merge), githubGet("/releases", "["+githubDraft+"]"),
		githubGet("/releases/15/assets", fmt.Sprintf("[%s]", githubUploaded)))

	err := client.Finish(t.Context(), githubTag, merge, "notes", map[string]string{cycleFile: strings.Repeat("0", 64)})
	if !errors.Is(err, errAsset) {
		t.Errorf("expected asset conflict, got %v", err)
	}
}

func TestChangedLocalAssetBlocksUpload(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), cycleFile)
	if err := os.WriteFile(path, []byte("changed"), assetMode); err != nil {
		t.Fatal(err)
	}

	client := githubFixture(t)
	if err := client.uploadAsset(t.Context(), githubRelease{ID: 15}, path, githubHash); !errors.Is(err, errAsset) {
		t.Fatalf("expected local checksum mismatch before upload, got %v", err)
	}
}

func TestFinishRejectsMovedTag(t *testing.T) {
	t.Parallel()

	client := githubFixture(t, githubRef(later))
	if err := client.Finish(t.Context(), githubTag, merge, "notes", nil); !errors.Is(err, errConflict) {
		t.Errorf("expected moved tag to block publication, got %v", err)
	}
}

func TestFinishRejectsUnexpectedPrerelease(t *testing.T) {
	t.Parallel()

	prerelease := strings.Replace(githubPublished, "{", `{"prerelease":true,`, 1)
	client := githubFixture(t, githubRef(merge), githubGet(cycleReleases, "["+githubDraft+"]"),
		githubGet(cycleAssets, "[]"), githubRef(merge), githubExchange{http.MethodPatch, cycleRelease, prerelease})

	if err := client.Finish(t.Context(), githubTag, merge, "notes", nil); !errors.Is(err, errGitHub) {
		t.Fatalf("expected rejection of a prerelease, got %v", err)
	}
}

const githubStarter = `{"name":"cli","id":41,"size":0,"state":"starter","digest":null}`

func TestRetryInterruptedUploadAfterAnotherRelease(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), cycleFile)
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}

	assets := map[string]string{path: githubHash}
	client := githubFixture(t,
		githubRef(merge), githubGet(cycleReleases, "["+githubDraft+"]"), githubGet(cycleAssets, "[]"),
		githubExchange{http.MethodPost, cycleAssets, "Bad Gateway"},
		githubRef(merge), githubGet(cycleReleases, "["+githubDraft+`,{"tag_name":"v0.1.10","id":16}]`),
		githubGet(cycleAssets, "["+githubStarter+"]"), githubExchange{http.MethodDelete, "/releases/assets/41", "{}"},
		githubExchange{http.MethodPost, cycleAssets, githubUploaded}, githubRef(merge),
		githubExchange{http.MethodPatch, cycleRelease, githubPublished}, githubRef(merge),
	)

	if err := client.Finish(t.Context(), githubTag, merge, "notes", assets); !errors.Is(err, errGitHub) {
		t.Fatalf("expected a failed upload, got %v", err)
	}

	if err := client.Finish(t.Context(), githubTag, merge, "notes", assets); err != nil {
		t.Fatal(err)
	}

	mock, ok := client.transport.(*githubTransport)
	if !ok || !strings.Contains(mock.publication, `"make_latest":"false"`) {
		t.Fatal("retry would displace v0.1.10 as latest")
	}
}

func TestNoRemovalOfAmbiguousOrPublishedAssets(t *testing.T) {
	t.Parallel()

	for _, test := range []struct{ release, assets string }{
		{githubPublished, githubStarter},
		{githubDraft, strings.Replace(githubStarter, cycleFile, "other", 1)},
		{githubDraft, strings.Replace(githubStarter, "41", "0", 1)},
		{githubDraft, strings.Replace(githubStarter, `"size":0`, `"size":1`, 1)},
		{githubDraft, strings.Replace(githubStarter, `"size":0,`, "", 1)},
		{githubDraft, strings.Replace(githubStarter, "null", `"sha256:different"`, 1)},
		{githubDraft, githubStarter + "," + githubUploaded},
	} {
		client := githubFixture(t, githubRef(merge), githubGet(cycleReleases, "["+test.release+"]"),
			githubGet(cycleAssets, "["+test.assets+"]"))
		err := client.Finish(t.Context(), githubTag, merge, "notes", map[string]string{cycleFile: githubHash})

		if !errors.Is(err, errAsset) {
			t.Fatalf("expected conflict for %s, got %v", test.assets, err)
		}
	}
}

func TestNewerStableRelease(t *testing.T) {
	t.Parallel()

	const newMajor = "v11.0.0"

	release := githubRelease{Tag: "v10.2.30"}

	for _, other := range []githubRelease{
		{Tag: newMajor}, {Tag: "v10.12.1"}, {Tag: "v10.2.31"}, {Tag: "v10.2.9999999999999999999999"},
	} {
		if !release.hasNewerStable(other) || other.hasNewerStable(release) {
			t.Errorf("wrong order for %s and %s", release.Tag, other.Tag)
		}
	}

	for _, other := range []githubRelease{
		release, {Tag: "v11"}, {Tag: "v11.0.0-rc.1"}, {Tag: newMajor, Draft: true}, {Tag: newMajor, Prerelease: true},
	} {
		if release.hasNewerStable(other) {
			t.Errorf("unexpected newer release: %+v", other)
		}
	}
}
