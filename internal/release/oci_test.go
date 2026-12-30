package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
	"oras.land/oras-go/v2/content/oci"
)

const (
	testAMD64 = "amd64"
	testARM64 = "arm64"
)

func TestRegistryIsolation(t *testing.T) {
	t.Parallel()

	for _, prefix := range []string{"https://oci.example/team", "oci.example/../admin", "oci.example/team:v1"} {
		if _, err := NewRegistry(prefix, "user", "password"); !errors.Is(err, errOCI) {
			t.Errorf("accepted invalid prefix %q: %v", prefix, err)
		}
	}

	store, err := NewRegistry("oci.example:5000/team", "user", "password")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.repository("../admin"); err == nil {
		t.Error("accepted parent repository")
	}

	if err := store.Archive(t.Context(), "base", "digest", "v1.0.0", "obsolete-v1"); !errors.Is(err, errOCI) {
		t.Error("accepted release tag for cleanup")
	}
}

type retiringRegistry struct{ fileRegistry }

func (store retiringRegistry) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodDelete && req.URL.Path == "/v2/team/"+planRepo+"/manifests/"+candidatePrefix+head {
		delete(store.candidateRegistry, req.URL.Path)

		return &http.Response{StatusCode: http.StatusAccepted, Request: req, Body: http.NoBody}, nil
	}

	return store.fileRegistry.RoundTrip(req)
}

func TestArchiveRejectsInvalidTargets(t *testing.T) {
	t.Parallel()

	cycle, _ := fileCycle(t)
	old, next := candidatePrefix+head, obsoletePrefix+head

	for _, target := range []struct{ repo, from, to string }{
		{planRepo, old, obsoletePrefix + later},
		{planRepo, candidatePrefix + "invalid", obsoletePrefix + "invalid"},
		{checkRepository, old, next},
	} {
		err := cycle.Store.Archive(t.Context(), target.repo, retiredHash, target.from, target.to)
		if !errors.Is(err, errOCI) {
			t.Fatalf("accepted invalid retirement %+v: %v", target, err)
		}
	}
}

func TestArchiveAfterInterruptedUntag(t *testing.T) {
	t.Parallel()

	const (
		prefix = "/v2/team/" + planRepo + "/manifests/"
		old    = candidatePrefix + head
		next   = obsoletePrefix + head
	)

	cycle, registry := fileCycle(t)
	cycle.Store.client.Client = &http.Client{Transport: retiringRegistry{fileRegistry{registry}}}
	hash := registry.seed(t, planRepo, recordType, "", []byte("{}"))
	registry[prefix+next] = registry[prefix+hash]

	if err := cycle.Store.Archive(t.Context(), planRepo, retiredHash, old, next); !errors.Is(err, errOCITag) {
		t.Fatalf("unexpected digest must block tag removal: %v", err)
	}

	for range 2 {
		if err := cycle.Store.Archive(t.Context(), planRepo, hash, old, next); err != nil {
			t.Fatal(err)
		}
	}

	if _, found := registry[prefix+old]; found || registry[prefix+hash].data == nil || registry[prefix+next].data == nil {
		t.Fatal("only the candidate tag should be gone")
	}
}

func TestReleaseReader(t *testing.T) {
	t.Parallel()

	const prefix = "oci.example/team"

	anonymous, err := releaseReader(prefix, "", "")
	if err != nil || anonymous.client.Credential != nil {
		t.Fatalf("expected anonymous access: %v", err)
	}

	if _, err = releaseReader(prefix, "reader", ""); !errors.Is(err, errCredential) {
		t.Fatalf("accepted incomplete credentials: %v", err)
	}

	private, err := releaseReader(prefix, "reader", "fixture")
	if err != nil || private.client.Credential == nil || private.client.Cache == anonymous.client.Cache {
		t.Fatalf("reader credentials must be independent: %v", err)
	}
}

func TestReleaseRequiresConsumerAccess(t *testing.T) {
	t.Parallel()

	cycle, registry := fileCycle(t)
	hash := registry.seed(t, stageName, recordType, "", []byte("{}"))
	path := "/v2/team/" + stageName + "/manifests/"
	registry[path+githubTag] = registry[path+hash]
	cycle.Public = cycle.Store

	reader, err := releaseReader("oci.example/team", "", "")
	if err != nil {
		t.Fatal(err)
	}

	reader.client.Client = &http.Client{Transport: fileRegistry{make(candidateRegistry)}}
	cycle.Reader = reader

	plan := Manifest{Images: map[string]string{stageName: hash}, Version: githubTag}
	if err := cycle.promote(t.Context(), plan); !errors.Is(err, errOCITag) {
		t.Fatalf("publisher can see the tag, consumer cannot: %v", err)
	}
}

// The registry accepted the manifest but only exposes it by digest.
type digestOnlyStore struct{ *memory.Store }

func (s digestOnlyStore) Tag(ctx context.Context, desc ocispec.Descriptor, _ string) error {
	if err := s.Store.Tag(ctx, desc, desc.Digest.String()); err != nil {
		return fmt.Errorf("store manifest by digest: %w", err)
	}

	return nil
}

func TestRecordRetry(t *testing.T) {
	t.Parallel()

	store := memory.New()
	data := []byte(`{"result":"success"}`)
	layer := content.NewDescriptorFromBytes(recordType, data)

	unconfirmed, err := putArtifact(t.Context(), digestOnlyStore{store}, "candidate-1", layer, bytes.NewReader(data))
	if unconfirmed != "" || !errors.Is(err, errOCITag) {
		t.Fatalf("accepted an unreadable tag: %q, %v", unconfirmed, err)
	}

	first, err := putArtifact(t.Context(), store, "candidate-1", layer, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}

	again, err := putArtifact(t.Context(), store, "candidate-1", layer, bytes.NewReader(data))
	if err != nil || again != first {
		t.Fatalf("retry returned %q, %v", again, err)
	}

	other := content.NewDescriptorFromBytes(recordType, []byte("{}"))
	if _, err = putArtifact(t.Context(), store, "candidate-1", other, nil); !errors.Is(err, errOCITag) {
		t.Fatalf("expected conflict, got %v", err)
	}

	got, err := getRecord(t.Context(), store, "candidate-1")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("changed record %s, %v", got, err)
	}
}

func TestAssetDownload(t *testing.T) {
	t.Chdir(t.TempDir())

	store := memory.New()
	data := []byte("binary")

	layer, err := oras.PushBytes(t.Context(), store, fileType, data)
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err = pullLayer(t.Context(), store, "app", layer); err != nil {
			t.Fatal(err)
		}
	}

	got, err := os.ReadFile("app")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("unexpected asset %q, %v", got, err)
	}

	if err = pullLayer(t.Context(), store, "../escape", layer); err == nil {
		t.Error("allowed path outside workspace")
	}

	layer.Size++
	if err = pullLayer(t.Context(), store, "app", layer); !errors.Is(err, errOCI) {
		t.Errorf("accepted mismatched file: %v", err)
	}
}

func pushJSON(t *testing.T, store *memory.Store, media string, value any) ocispec.Descriptor {
	t.Helper()

	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}

	desc, err := oras.PushBytes(t.Context(), store, media, data)
	if err != nil {
		t.Fatal(err)
	}

	return desc
}

func platformImage(t *testing.T, store *memory.Store, arch string) ocispec.Descriptor {
	t.Helper()

	platform := ocispec.Platform{OS: "linux", Architecture: arch}
	labels := map[string]string{
		"org.opencontainers.image.title":       "ci",
		"org.opencontainers.image.description": "test",
		"org.opencontainers.image.licenses":    "MIT",
		"org.opencontainers.image.authors":     "RevoTale",
	}

	image := ocispec.Image{Platform: platform, Config: ocispec.ImageConfig{Labels: labels}}
	config := pushJSON(t, store, ocispec.MediaTypeImageConfig, image)
	manifest := ocispec.Manifest{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageManifest,
		Config: config, Layers: []ocispec.Descriptor{}}
	desc := pushJSON(t, store, manifest.MediaType, manifest)
	desc.Platform = &platform

	return desc
}

func testRoot(t *testing.T, store *memory.Store, root ocispec.Descriptor) string {
	t.Helper()

	hash := root.Digest.String()
	// A registry resolves stored manifests by digest. The in-memory store needs a reference.
	if err := store.Tag(t.Context(), root, hash); err != nil {
		t.Fatal(err)
	}

	return hash
}

func testIndex(t *testing.T, store *memory.Store, entries ...ocispec.Descriptor) string {
	t.Helper()

	index := ocispec.Index{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageIndex, Manifests: entries}

	return testRoot(t, store, pushJSON(t, store, index.MediaType, index))
}

func singleManifestLayout(t *testing.T, src oras.ReadOnlyTarget, hash string) *buildLayout {
	t.Helper()

	path := t.TempDir()

	dst, err := oci.New(path)
	if err != nil {
		t.Fatal(err)
	}

	if err = copyOCI(t.Context(), src, dst, hash, "build"); err != nil {
		t.Fatal(err)
	}

	dir, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { closeReadOnly(dir) })

	layout, err := readLayout(dir)
	if err != nil || layout.root.Digest.String() != hash {
		t.Fatalf("read exported image %s: %v", hash, err)
	}

	return layout
}

func TestSingleManifestPromotion(t *testing.T) {
	t.Parallel()

	for _, arch := range []string{testAMD64, testARM64} {
		build, dst := memory.New(), memory.New()
		image := platformImage(t, build, arch)
		image.Platform = nil // The registry returns only the manifest. Check its config.
		hash := testRoot(t, build, image)
		src := singleManifestLayout(t, build, hash)

		if err := verifyOCI(t.Context(), src, hash, imagePlatform("linux/"+arch)); err != nil {
			t.Fatal(err)
		}

		if err := verifyOCI(t.Context(), src, hash, ""); !errors.Is(err, errOCI) {
			t.Fatalf("accepted one manifest for a dual-platform release: %v", err)
		}

		for range 2 {
			if err := copyOCI(t.Context(), src, dst, hash, githubTag); err != nil {
				t.Fatal(err)
			}
		}

		got, err := dst.Resolve(t.Context(), githubTag)
		if err != nil || got.Digest != image.Digest {
			t.Fatalf("published %s, expected %s, %v", got.Digest, image.Digest, err)
		}
	}
}

func TestRejectNullLayersBeforeStaging(t *testing.T) {
	t.Parallel()

	src := memory.New()
	desc := platformImage(t, src, testAMD64)

	manifest, err := readManifest(t.Context(), src, desc)
	if err != nil {
		t.Fatal(err)
	}

	manifest.Layers = nil
	hash := testRoot(t, src, pushJSON(t, src, manifest.MediaType, manifest))

	if err = verifyOCI(t.Context(), src, hash, linuxAMD64); !errors.Is(err, errOCI) {
		t.Fatalf("accepted a manifest with null layers: %v", err)
	}
}

func attestationImage(t *testing.T, src *memory.Store) ocispec.Descriptor {
	t.Helper()

	config := pushJSON(t, src, ocispec.MediaTypeEmptyJSON, struct{}{})
	manifest := ocispec.Manifest{SchemaVersion: 2, MediaType: ocispec.MediaTypeImageManifest,
		Config: config, Layers: []ocispec.Descriptor{}}
	proof := pushJSON(t, src, manifest.MediaType, manifest)
	proof.Platform = &ocispec.Platform{OS: attestationPlatform, Architecture: attestationPlatform}
	proof.Annotations = map[string]string{"vnd.docker.reference.type": "attestation-manifest"}

	return proof
}

func TestSinglePlatformIndex(t *testing.T) {
	t.Parallel()

	src := memory.New()
	image := platformImage(t, src, testAMD64)
	proof := attestationImage(t, src)
	hash := testIndex(t, src, image, proof)

	if err := verifyOCI(t.Context(), src, hash, linuxAMD64); err != nil {
		t.Fatal(err)
	}

	for _, p := range []imagePlatform{"", linuxARM64} {
		if err := verifyOCI(t.Context(), src, hash, p); !errors.Is(err, errOCI) {
			t.Fatalf("accepted AMD64 for %q: %v", p, err)
		}
	}

	wrong := image
	wrong.Platform = &ocispec.Platform{OS: image.Platform.OS, Architecture: testARM64}
	missing := image
	missing.Platform = nil
	contradictory := platformImage(t, src, testARM64)
	contradictory.Annotations = proof.Annotations

	for _, entries := range [][]ocispec.Descriptor{{image, image}, {wrong}, {missing}, {proof}, {image, contradictory}} {
		if err := verifyOCI(t.Context(), src, testIndex(t, src, entries...), linuxAMD64); !errors.Is(err, errOCI) {
			t.Errorf("accepted invalid index: %v", err)
		}
	}
}

func TestCandidateRequiresMetadataOnEveryPlatform(t *testing.T) {
	t.Parallel()

	for _, arch := range []string{testARM64, testAMD64} {
		image := ocispec.Image{OS: "linux", Architecture: arch}
		image.Config.Labels = map[string]string{
			"org.opencontainers.image.title":       "tool",
			"org.opencontainers.image.description": "Build tools",
			"org.opencontainers.image.licenses":    "MIT",
			"org.opencontainers.image.authors":     "RevoTale",
		}

		for key, value := range image.Config.Labels {
			image.Config.Labels[key] = " \t"
			if err := verifyLabels(&image); !errors.Is(err, errOCI) {
				t.Errorf("accepted blank %s on %s", key, arch)
			}

			image.Config.Labels[key] = value
		}
	}
}

func TestMultiPlatformPromotion(t *testing.T) {
	t.Parallel()

	src, dst := memory.New(), memory.New()
	entries := []ocispec.Descriptor{platformImage(t, src, testARM64), platformImage(t, src, testAMD64)}
	hash := testIndex(t, src, entries...)

	for range 2 {
		if err := copyOCI(t.Context(), src, dst, hash, "v1.0.0"); err != nil {
			t.Fatal(err)
		}
	}

	if err := verifyOCI(t.Context(), src, hash, ""); err != nil {
		t.Fatal(err)
	}

	if err := verifyPlatforms(t.Context(), dst, entries, ""); err != nil {
		t.Fatal(err)
	}

	if err := verifyPlatforms(t.Context(), dst, entries[:1], ""); !errors.Is(err, errOCI) {
		t.Errorf("accepted incomplete platform list: %v", err)
	}

	if err := copyOCI(t.Context(), src, dst, entries[0].Digest.String(), "v1.0.0"); !errors.Is(err, errOCITag) {
		t.Errorf("expected tag conflict, got %v", err)
	}
}

func TestRejectExtraPlatform(t *testing.T) {
	t.Parallel()

	src := memory.New()
	hash := testIndex(t, src, platformImage(t, src, testARM64), platformImage(t, src, testAMD64))

	if err := verifyOCI(t.Context(), src, hash, linuxAMD64); !errors.Is(err, errOCI) {
		t.Errorf("accepted unexpected ARM64 image: %v", err)
	}
}
