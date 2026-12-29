package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
)

const (
	cycleFile     = "cli"
	cycleData     = "abc"
	cycleNotes    = "## [0.1.9](url)"
	cycleAssets   = "/releases/15/assets"
	cycleReleases = "/releases"
	cycleRelease  = "/releases/15"
)

type candidateBlob struct {
	media string
	data  []byte
}

// A retry must work even with read-only access to previously sealed OCI artifacts.
type candidateRegistry map[string]candidateBlob

func (store candidateRegistry) RoundTrip(req *http.Request) (*http.Response, error) {
	item, ok := store[req.URL.Path]
	if !ok || (req.Method != http.MethodGet && req.Method != http.MethodHead) {
		return nil, fmt.Errorf("%w: unexpected %s %s", errOCI, req.Method, req.URL.Path)
	}

	headers := make(http.Header)
	headers.Set("Content-Type", item.media)
	headers.Set("Content-Length", strconv.Itoa(len(item.data)))
	headers.Set("Docker-Content-Digest", digest.FromBytes(item.data).String())

	return &http.Response{
		Request: req, StatusCode: http.StatusOK, Header: headers,
		ContentLength: int64(len(item.data)), Body: io.NopCloser(bytes.NewReader(item.data)),
	}, nil
}

func (store candidateRegistry) seed(t *testing.T, repo, media, name string, data []byte) string {
	t.Helper()

	layer := content.NewDescriptorFromBytes(media, data)
	if name != "" {
		layer.Annotations = map[string]string{ocispec.AnnotationTitle: name}
	}

	record := ocispec.Manifest{
		SchemaVersion: 2,
		MediaType:     ocispec.MediaTypeImageManifest, ArtifactType: media,
		Config: ocispec.DescriptorEmptyJSON, Layers: []ocispec.Descriptor{layer},
	}

	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}

	hash := digest.FromBytes(raw).String()
	prefix := "/v2/team/" + repo
	empty := ocispec.DescriptorEmptyJSON
	store[prefix+"/blobs/"+empty.Digest.String()] = candidateBlob{empty.MediaType, []byte("{}")}
	store[prefix+"/blobs/"+layer.Digest.String()] = candidateBlob{media, data}
	store[prefix+"/manifests/"+hash] = candidateBlob{record.MediaType, raw}
	store[prefix+"/manifests/"+candidatePrefix+head] = store[prefix+"/manifests/"+hash]

	return hash
}

func (store candidateRegistry) seedCheck(t *testing.T, name string) {
	t.Helper()

	record, err := checkResult(testRepo, githubTree, checkEnv, name)
	if err != nil {
		t.Fatal(err)
	}

	hash := store.seed(t, checkRepository, recordType, "", record.data)
	prefix := "/v2/team/" + checkRepository + "/manifests/"
	store[prefix+record.tag] = store[prefix+hash]
}

func sealedCycle(t *testing.T, images ...string) (Cycle, string) {
	t.Helper()

	store, err := NewRegistry("oci.example/team", "reader", "fixture")
	if err != nil {
		t.Fatal(err)
	}

	transport := make(candidateRegistry)
	store.client.Client = &http.Client{Transport: transport}
	transport.seedCheck(t, checkLint)
	transport.seedCheck(t, checkUnit)

	cycle := Cycle{Store: store, Owner: checkBot, Images: images, Files: []string{cycleFile},
		Commit: merge, Tree: githubTree, Environment: checkEnv}
	if len(images) > 0 {
		cycle.ImagePlatform = linuxAMD64
	}

	return cycle, transport.seedPlan(t, cycle)
}

func (store candidateRegistry) seedPlan(t *testing.T, cycle Cycle) string {
	t.Helper()

	file := store.seed(t, fileRepo(cycleFile), fileType, cycleFile, []byte(cycleData))
	plan := Manifest{
		Source:  Source{Repo: testRepo, Base: testBase, HeadSHA: head, Number: 15, Tree: githubTree},
		Version: githubTag, Environment: checkEnv, ImagePlatform: cycle.ImagePlatform,
		Checks: []string{checkLint, checkUnit, "artifact-test"},
		Images: map[string]string{}, Files: map[string]File{cycleFile: {Digest: file, SHA256: githubHash}},
	}

	if len(cycle.Images) > 0 {
		plan.Checks = append(plan.Checks, "consumer-smoke")
	}

	for _, name := range cycle.Images {
		plan.Images[name] = store.seedImage(t, name)
	}

	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}

	return store.seed(t, planRepo, recordType, "", raw)
}

func cycleCommit(sha string) githubExchange {
	return githubGet("/git/commits/"+sha, `{"sha":"`+sha+`","tree":{"sha":"`+githubTree+`"}}`)
}

func cycleStatus(hash string) githubExchange {
	workflow := candidateReportJSON(nativeCandidateContext, "woodpecker", checkURL, successState)
	seal := candidateReportJSON(planStatus, checkBot, checkURL, successState)

	return githubGet("/commits/"+head+"/statuses", "["+workflow+","+strings.Replace(seal, statusDigest, hash, 1)+"]")
}

func statusEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("CI_SYSTEM_URL", checkOrigin)
	t.Setenv("CI_REPO_ID", "4")
	t.Setenv("CI_PIPELINE_URL", checkOrigin+"/repos/4/pipeline/90")
	t.Setenv("CI_WORKFLOW_NUMBER", "3")
	t.Setenv("UCI_CANDIDATE_OWNER", checkBot)
}

func cycleMerge(hash string) []githubExchange {
	return []githubExchange{
		githubGet("/commits/"+merge+"/pulls", "["+githubClosed+"]"),
		githubGet("/pulls/15", githubClosed), cycleCommit(merge), cycleStatus(hash),
	}
}

func writeCycleNotes(t *testing.T) {
	t.Helper()

	if err := os.WriteFile(changeFile, []byte("# Changelog\n\n"+cycleNotes+"\n"), assetMode); err != nil {
		t.Fatal(err)
	}
}

func TestSealRequiresProtectedChecks(t *testing.T) {
	t.Parallel()

	cycle, store := fileCycle(t)
	cycle.Forge = githubFixture(t)

	for _, name := range []string{checkLint, checkUnit} {
		_, err := cycle.Seal(t.Context(), githubTag)
		if !errors.Is(err, errUnverified) || !strings.Contains(err.Error(), name) {
			t.Fatalf("expected rejection without %s, got %v", name, err)
		}

		store.seedCheck(t, name)
	}
}

func TestSealRetry(t *testing.T) {
	statusEnvironment(t)
	t.Setenv("CI_PIPELINE_RERUNS", "1")

	cycle, want := sealedCycle(t)
	cycle.Commit = head
	restoreCandidate(t, cycle)

	cycle.Forge = githubFixture(t,
		githubGet("/pulls", "["+githubPullJSON+`,"state":"open"}]`),
		prepareHead(testBase, later),
		githubGet("/compare/"+later+"..."+head, `{"status":"ahead","merge_base_commit":{"sha":"`+later+`"}}`),
		cycleCommit(head), cycleCommit(head),
		githubExchange{http.MethodPost, "/statuses/" + head, "{}"},
	)

	got, err := cycle.Seal(t.Context(), githubTag)
	if err != nil || got != want {
		t.Fatalf("sealed %q, %v, want %q", got, err, want)
	}
}

func TestLoadRejectsChangedInputs(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	statusEnvironment(t)

	cycle, hash := sealedCycle(t)
	pull := Merge{Merged: true, SHA: merge, MergedAt: mergeTime(),
		Source: Source{Repo: testRepo, Base: testBase, HeadSHA: head, Number: 15, Tree: githubTree}}
	cycle.Forge = githubFixture(t, cycleStatus("sha256:"+githubHash), cycleStatus(hash), cycleStatus(hash))

	cycle.Tree = later
	if _, err := cycle.Load(t.Context(), pull, githubTag); !errors.Is(err, errUnverified) {
		t.Errorf("accepted changed tree: %v", err)
	}

	cycle.Tree = githubTree
	if _, err := cycle.Load(t.Context(), pull, githubTag); !errors.Is(err, errPlan) {
		t.Errorf("accepted different status digest: %v", err)
	}

	cycle.Environment = "changed"
	if _, err := cycle.Load(t.Context(), pull, githubTag); !errors.Is(err, errPlan) {
		t.Errorf("accepted changed environment: %v", err)
	}

	cycle.Environment = checkEnv
	cycle.Files = []string{"another"}

	if _, err := cycle.Load(t.Context(), pull, githubTag); !errors.Is(err, errPlan) {
		t.Errorf("accepted changed files: %v", err)
	}
}

func TestMissingSourceBlocksTag(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	statusEnvironment(t)
	t.Chdir(t.TempDir())
	writeCycleNotes(t)

	cycle, hash := sealedCycle(t)

	store, ok := cycle.Store.client.Client.Transport.(candidateRegistry)
	if !ok {
		t.Fatal("expected in-memory registry")
	}

	// Keep the sealed manifest but lose its file. No tag request is expected.
	for key := range store {
		if strings.Contains(key, "/"+fileRepo(cycleFile)+"/blobs/sha256:"+githubHash) {
			delete(store, key)
		}
	}

	cycle.Forge = githubFixture(t, cycleMerge(hash)...)
	if err := cycle.Main(t.Context()); !errors.Is(err, errOCITag) {
		t.Fatalf("tagged missing source: %v", err)
	}
}

func TestMainRetryAndTagConflict(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	statusEnvironment(t)
	t.Chdir(t.TempDir())
	writeCycleNotes(t)

	cycle, hash := sealedCycle(t)
	steps := append(cycleMerge(hash), githubGet(githubRefPath, ""),
		githubExchange{http.MethodPost, testTagRefs, "{}"}, githubRef(merge))
	cycle.Forge = githubFixture(t, steps...)

	if err := cycle.Main(t.Context()); err != nil {
		t.Fatal(err)
	}

	cycle.Forge = githubFixture(t, append(cycleMerge(hash), githubRef(merge))...)
	if err := cycle.Main(t.Context()); err != nil {
		t.Fatal(err)
	}

	cycle.Forge = githubFixture(t, append(cycleMerge(hash), githubRef(later))...)
	if err := cycle.Main(t.Context()); !errors.Is(err, errConflict) {
		t.Errorf("accepted moved tag: %v", err)
	}
}

func publishFixture(t *testing.T, hash string, steps ...githubExchange) *GitHub {
	t.Helper()

	requests := append([]githubExchange{githubRef(merge)}, cycleMerge(hash)...)
	requests = append(requests, githubRef(merge))

	return githubFixture(t, append(requests, steps...)...)
}

func TestPublishResumesAfterUpload(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	statusEnvironment(t)
	t.Chdir(t.TempDir())
	writeCycleNotes(t)

	cycle, hash := sealedCycle(t)
	draft := strings.Replace(githubDraft, "notes", cycleNotes, 1)
	published := strings.Replace(githubPublished, "notes", cycleNotes, 1)
	cycle.Forge = publishFixture(t, hash,
		githubGet(cycleReleases, "[]"), githubExchange{http.MethodPost, cycleReleases, draft},
		githubGet(cycleAssets, "[]"), githubExchange{http.MethodPost, cycleAssets, githubUploaded},
		githubRef(merge), githubExchange{http.MethodPatch, cycleRelease, ""},
	)

	if err := cycle.Publish(t.Context(), githubTag); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected interrupted publication, got %v", err)
	}

	data, err := os.ReadFile(filepath.Join(assetDir, cycleFile))
	if err != nil || string(data) != cycleData {
		t.Fatalf("restored %q, %v", data, err)
	}

	checkDraftRetry(t, cycle, hash, draft, published)
}

func checkDraftRetry(t *testing.T, cycle Cycle, hash, draft, published string) {
	t.Helper()

	cycle.Forge = publishFixture(t, hash, githubGet(cycleReleases, "["+draft+"]"),
		githubGet(cycleAssets, "["+githubUploaded+"]"), githubRef(merge),
		githubExchange{http.MethodPatch, cycleRelease, published}, githubRef(merge))
	if err := cycle.Publish(t.Context(), githubTag); err != nil {
		t.Fatal(err)
	}

	cycle.Forge = publishFixture(t, hash, githubGet(cycleReleases, "["+published+"]"),
		githubGet(cycleAssets, "["+githubUploaded+"]"), githubRef(merge))
	if err := cycle.Publish(t.Context(), githubTag); err != nil {
		t.Fatal(err)
	}
}
