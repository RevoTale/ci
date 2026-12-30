package release

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
)

// Blobs are already present. Record every attempt to write a release tag.
type publicRegistry struct {
	fileRegistry

	writes []string
}

func (store *publicRegistry) RoundTrip(req *http.Request) (*http.Response, error) {
	path := req.URL.Path
	if req.Method != http.MethodPut || !strings.HasSuffix(path, "/manifests/"+githubTag) {
		return store.fileRegistry.RoundTrip(req)
	}

	store.writes = append(store.writes, path)

	data, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, fmt.Errorf("read image tag: %w", err)
	}

	store.candidateRegistry[path] = candidateBlob{ocispec.MediaTypeImageManifest, data}
	headers := make(http.Header)
	headers.Set("Docker-Content-Digest", digest.FromBytes(data).String())

	return &http.Response{StatusCode: http.StatusCreated, Request: req, Header: headers, Body: http.NoBody}, nil
}

func (store candidateRegistry) seedImage(t *testing.T, name string) string {
	t.Helper()

	src := memory.New()
	root := platformImage(t, src, testAMD64)

	manifest, err := readManifest(t.Context(), src, root)
	if err != nil {
		t.Fatal(err)
	}

	for kind, desc := range map[string]ocispec.Descriptor{"manifests": root, "blobs": manifest.Config} {
		data, err := content.FetchAll(t.Context(), src, desc)
		if err != nil {
			t.Fatal(err)
		}

		store["/v2/team/"+name+"/"+kind+"/"+desc.Digest.String()] = candidateBlob{desc.MediaType, data}
	}

	return root.Digest.String()
}

func mixedRelease(t *testing.T) (Cycle, string, *publicRegistry) {
	t.Helper()
	statusEnvironment(t)
	writeCycleNotes(t)

	cycle, hash := sealedCycle(t, "base", stageName)

	store, ok := cycle.Store.client.Client.Transport.(candidateRegistry)
	if !ok {
		t.Fatal("expected in-memory registry")
	}

	public := &publicRegistry{fileRegistry: fileRegistry{maps.Clone(store)}}
	cycle.Public = testReleaseRegistry(t, public)
	cycle.Reader = testReleaseRegistry(t, public.fileRegistry)

	return cycle, hash, public
}

func testReleaseRegistry(t *testing.T, transport http.RoundTripper) *Registry {
	t.Helper()

	target, err := releaseReader("public.example/team", "", "")
	if err != nil {
		t.Fatal(err)
	}

	target.client.Client = &http.Client{Transport: transport}

	return target
}

func TestAssetConflictStopsImagePublication(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	t.Chdir(t.TempDir())

	cycle, hash, public := mixedRelease(t)
	draft := strings.Replace(githubDraft, "notes", cycleNotes, 1)
	conflict := strings.Replace(githubUploaded, githubHash, strings.Repeat("0", 64), 1)
	cycle.Forge = publishFixture(t, hash, githubGet(cycleReleases, "["+draft+"]"),
		githubGet(cycleAssets, "["+conflict+"]"))

	if err := cycle.Publish(t.Context(), githubTag); !errors.Is(err, errAsset) || len(public.writes) != 0 {
		t.Fatalf("draft conflict: %v, public tag writes: %v", err, public.writes)
	}
}

func TestPublishedReleaseCannotOverrideImageConflict(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	t.Chdir(t.TempDir())

	cycle, hash, public := mixedRelease(t)
	published := strings.Replace(githubPublished, "notes", cycleNotes, 1)
	cycle.Forge = publishFixture(t, hash, githubGet(cycleReleases, "["+published+"]"),
		githubGet(cycleAssets, "["+githubUploaded+"]"))
	public.candidateRegistry["/v2/team/buildx/manifests/"+githubTag] =
		candidateBlob{ocispec.MediaTypeImageManifest, []byte("{}")}

	if err := cycle.Publish(t.Context(), githubTag); !errors.Is(err, errConflict) || len(public.writes) != 0 {
		t.Fatalf("conflicting second tag: %v, public tag writes: %v", err, public.writes)
	}
}

func TestPublishResumesAfterFirstImage(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	t.Chdir(t.TempDir())

	cycle, hash, public := mixedRelease(t)
	reader := cycle.Reader
	cycle.Reader = testReleaseRegistry(t, fileRegistry{make(candidateRegistry)})
	cycle.Forge = publishFixture(t, hash, githubGet(cycleReleases, "[]"))
	want := []string{"/v2/team/base/manifests/" + githubTag, "/v2/team/buildx/manifests/" + githubTag}

	if err := cycle.Publish(t.Context(), githubTag); !errors.Is(err, errOCITag) || !slices.Equal(public.writes, want[:1]) {
		t.Fatalf("consumer failure: %v, writes: %v", err, public.writes)
	}

	cycle.Reader = reader
	draft := strings.Replace(githubDraft, "notes", cycleNotes, 1)
	published := strings.Replace(githubPublished, "notes", cycleNotes, 1)
	cycle.Forge = publishFixture(t, hash, githubGet(cycleReleases, "[]"), githubRef(merge),
		githubGet(cycleReleases, "[]"), githubExchange{http.MethodPost, cycleReleases, draft},
		githubGet(cycleAssets, "[]"), githubExchange{http.MethodPost, cycleAssets, githubUploaded},
		githubRef(merge), githubExchange{http.MethodPatch, cycleRelease, published}, githubRef(merge))

	if err := cycle.Publish(t.Context(), githubTag); err != nil || !slices.Equal(public.writes, want) {
		t.Fatalf("retry: %v, writes: %v", err, public.writes)
	}

	verifyReplay(t, cycle, hash, published, public)
}

func verifyReplay(t *testing.T, cycle Cycle, hash, published string, public *publicRegistry) {
	t.Helper()

	public.writes = nil
	releases := githubGet(cycleReleases, "["+published+"]")
	assets := githubGet(cycleAssets, "["+githubUploaded+"]")
	cycle.Forge = publishFixture(t, hash, releases, assets, githubRef(merge), releases, assets, githubRef(merge))

	if err := cycle.Publish(t.Context(), githubTag); err != nil || len(public.writes) != 0 {
		t.Fatalf("replay: %v, writes: %v", err, public.writes)
	}
}
