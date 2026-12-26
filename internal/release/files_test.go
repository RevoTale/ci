package release

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// During an incomplete seal the final manifest and some file tags may not exist.
type fileRegistry struct{ candidateRegistry }

func (store fileRegistry) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, ok := store.candidateRegistry[req.URL.Path]; !ok && req.Method == http.MethodHead {
		return &http.Response{StatusCode: http.StatusNotFound, Request: req, Body: http.NoBody}, nil
	}

	return store.candidateRegistry.RoundTrip(req)
}

func fileCycle(t *testing.T) (Cycle, candidateRegistry) {
	t.Helper()

	store, err := NewRegistry("oci.example/team", "reader", "fixture")
	if err != nil {
		t.Fatal(err)
	}

	transport := make(candidateRegistry)
	store.client.Client = &http.Client{Transport: fileRegistry{transport}}

	cycle := Cycle{Store: store, Files: []string{cycleFile}, Commit: head, Tree: githubTree, Environment: checkEnv}

	return cycle, transport
}

func prepareFileAttempt(t *testing.T, cycle Cycle) {
	t.Helper()
	prepareCheckWorkspace(t)
	t.Setenv("CI_REPO", testRepo)
	t.Setenv(checkBranch, "next-release/main")
	t.Setenv(checkCommit, head)
	writeCycleNotes(t)

	cycle.Forge = githubFixture(t,
		githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`),
		prepareHead(testBase, later),
		githubGet("/compare/"+later+"..."+head, `{"status":"ahead","merge_base_commit":{"sha":"`+later+`"}}`),
		cycleCommit(head),
	)

	if err := cycle.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}

	// A cache hit must work without the task binary or even a Taskfile.
	t.Setenv("PATH", t.TempDir())
}

func restoreCandidate(t *testing.T, cycle Cycle) {
	t.Helper()
	prepareFileAttempt(t, cycle)

	if err := RunFiles(t.Context()); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(assetDir, cycleFile))
	if err != nil || string(got) != cycleData {
		t.Fatalf("restored file = %q, %v", got, err)
	}
}

func incompleteSeal(t *testing.T) (Cycle, Source, candidateRegistry) {
	t.Helper()

	cycle, store := fileCycle(t)
	source := Source{Repo: testRepo, Base: testBase, HeadSHA: head, Number: 15, Tree: githubTree}

	key, err := cycle.fileKey(source, githubTag)
	if err != nil {
		t.Fatal(err)
	}

	raw, err := json.Marshal(map[string]File{cycleFile: {SHA256: githubHash}})
	if err != nil {
		t.Fatal(err)
	}

	hash := store.seed(t, checkRepository, recordType, "", raw)
	prefix := "/v2/team/" + checkRepository + "/manifests/"
	store[prefix+key] = store[prefix+hash]

	return cycle, source, store
}

func TestRecoverFilesBeforeManifest(t *testing.T) {
	t.Setenv("CI_PIPELINE_RERUNS", "1")

	cycle, source, store := incompleteSeal(t)
	hash := store.seed(t, fileRepo(cycleFile), fileType, cycleFile, []byte(cycleData))
	restoreCandidate(t, cycle)

	plan := Manifest{Source: source, Version: githubTag}
	if err := cycle.collectFiles(t.Context(), &plan); err != nil {
		t.Fatal(err)
	}

	if asset := plan.Files[cycleFile]; asset.Digest != hash || asset.SHA256 != githubHash {
		t.Fatalf("changed file identity: %+v", asset)
	}

	if err := os.WriteFile(filepath.Join(assetDir, cycleFile), []byte("changed"), assetMode); err != nil {
		t.Fatal(err)
	}

	if err := cycle.collectFiles(t.Context(), &plan); !errors.Is(err, errOCI) {
		t.Fatalf("accepted modified recovered bytes: %v", err)
	}
}

func TestFileBuildWithoutCompleteUpload(t *testing.T) {
	cycle, _, _ := incompleteSeal(t)
	prepareFileAttempt(t, cycle)

	if err := RunFiles(t.Context()); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("expected an attempt to run Task: %v", err)
	}

	t.Setenv("CI_PIPELINE_RERUNS", "2")

	if err := RunFiles(t.Context()); err == nil || errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("stale build decision accepted: %v", err)
	}
}

func TestFileReuseRejectsUnknownInputs(t *testing.T) {
	t.Parallel()

	cycle, source, store := incompleteSeal(t)
	store.seed(t, fileRepo(cycleFile), fileType, cycleFile, []byte(cycleData))

	cycle.Environment = "different"

	if _, _, err := cycle.recoverFiles(t.Context(), source, githubTag); !errors.Is(err, errPlan) {
		t.Fatalf("accepted files with missing proof: %v", err)
	}

	cycle, _ = sealedCycle(t)
	cycle.Commit = head
	source.Number++

	if _, _, err := cycle.recoverFiles(t.Context(), source, githubTag); !errors.Is(err, errPlan) {
		t.Fatalf("reused another PR's manifest: %v", err)
	}
}

func TestNeverRebuildMissingSealedFile(t *testing.T) {
	t.Parallel()

	cycle, _ := fileCycle(t)
	files := map[string]File{cycleFile: {SHA256: githubHash, Digest: retiredHash}}

	if _, err := cycle.resolveFiles(t.Context(), files, true); !errors.Is(err, errOCITag) {
		t.Fatalf("allowed rebuilding a lost sealed file: %v", err)
	}
}

func TestFileNames(t *testing.T) {
	t.Parallel()

	if !validFiles([]string{"dist/CLI-arm64", "dist/CLI-amd64.tar.gz"}) {
		t.Fatal("rejected unique release assets")
	}

	for _, paths := range [][]string{nil, {"../cli"}, {"cli/"}, {"a/cli", "b/CLI"}, {"name with spaces"}, {"cli+"}} {
		if validFiles(paths) {
			t.Fatalf("accepted conflicting or invalid file names %q", paths)
		}
	}
}

func TestFileMarkerBindsOutputAndAttempt(t *testing.T) {
	t.Setenv("CI_PIPELINE_RERUNS", "0")

	cycle, source, _ := incompleteSeal(t)
	prepareFileAttempt(t, cycle)

	plan := Manifest{Version: githubTag, Source: source, Files: make(map[string]File)}

	if err := os.WriteFile(".uci.json", []byte(`{"files":["cli"]}`), assetMode); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(cycleFile, []byte(cycleData), assetMode); err != nil {
		t.Fatal(err)
	}

	if err := cycle.recordFileHashes(t.Context(), &plan); !errors.Is(err, errPlan) {
		t.Fatalf("missing marker accepted: %v", err)
	}

	if err := markTestedFiles(); err != nil {
		t.Fatal(err)
	}

	if err := cycle.recordFileHashes(t.Context(), &plan); err != nil {
		t.Fatal(err)
	}

	checkFileMarkerMismatch(t, cycle, &plan)
}

func checkFileMarkerMismatch(t *testing.T, cycle Cycle, plan *Manifest) {
	t.Helper()
	t.Setenv("CI_PIPELINE_RERUNS", "1")

	if err := cycle.recordFileHashes(t.Context(), plan); !errors.Is(err, errPlan) {
		t.Fatalf("stale marker accepted: %v", err)
	}

	t.Setenv("CI_PIPELINE_RERUNS", "0")

	if err := os.WriteFile(cycleFile, []byte("changed"), assetMode); err != nil {
		t.Fatal(err)
	}

	if err := cycle.recordFileHashes(t.Context(), plan); !errors.Is(err, errPlan) {
		t.Fatalf("changed output accepted: %v", err)
	}
}
