package release

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"
)

// BuildKit marks attestation descriptors as unknown/unknown.
const attestationPlatform = "unknown"

// Record the verified local layout before the tag becomes visible. A lost
// response after the registry write can then be recovered on the next run.
func (r *Registry) publishLayout(ctx context.Context, build imageBuild, path string) (string, error) {
	if !filepath.IsLocal(path) {
		return "", errOCI
	}

	dir, err := openLayoutDir(path)
	if err != nil {
		return "", fmt.Errorf("open OCI layout: %w", err)
	}
	defer closeReadOnly(dir)

	src, err := readLayout(dir)
	if err != nil {
		return "", err
	}

	hash := src.root.Digest.String()
	if err = r.recordLayout(ctx, src, build, hash); err != nil {
		return "", err
	}

	dst, err := r.repository(build.Name)
	if err != nil {
		return "", err
	}

	if err = copyOCI(ctx, src, dst, hash, candidatePrefix+build.Source.HeadSHA); err != nil {
		return "", err
	}

	return hash, nil
}

func (r *Registry) recordLayout(ctx context.Context, src *buildLayout, build imageBuild, hash string) error {
	if err := verifyOCI(ctx, src, hash, build.ImagePlatform); err != nil {
		return err
	}

	result, err := build.record(hash)
	if err != nil {
		return err
	}

	_, err = r.Put(ctx, checkRepository, result.tag, result.data)

	return err
}

func openLayoutDir(path string) (*os.Root, error) {
	workspace, err := os.OpenRoot(".")
	if err != nil {
		return nil, fmt.Errorf("open workspace: %w", err)
	}
	defer closeReadOnly(workspace)

	dir, err := workspace.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("open layout: %w", err)
	}

	return dir, nil
}

// Buildx can export the index directly or wrap it as one entry in index.json.
type buildLayout struct {
	*oci.ReadOnlyStorage

	root  ocispec.Descriptor
	index []byte
}

func readLayout(dir *os.Root) (*buildLayout, error) {
	file, err := dir.Open("index.json")
	if err != nil {
		return nil, fmt.Errorf("open index: %w", err)
	}
	defer closeReadOnly(file)

	data, err := io.ReadAll(io.LimitReader(file, maxOCIJSON+1))
	if err != nil {
		return nil, fmt.Errorf("read index: %w", err)
	}

	index, err := decodeIndex(data)
	if err != nil {
		return nil, err
	}

	src := &buildLayout{ReadOnlyStorage: oci.NewStorageFromFS(dir.FS())}
	if len(index.Manifests) == 1 {
		src.root = index.Manifests[0]
	} else {
		src.root = content.NewDescriptorFromBytes(ocispec.MediaTypeImageIndex, data)
		src.index = data
	}

	return src, nil
}

func (s *buildLayout) Resolve(_ context.Context, ref string) (ocispec.Descriptor, error) {
	if ref != s.root.Digest.String() {
		return ocispec.Descriptor{}, errOCI
	}

	return s.root, nil
}

func (s *buildLayout) Fetch(ctx context.Context, desc ocispec.Descriptor) (io.ReadCloser, error) {
	if s.index != nil && desc.Digest == s.root.Digest {
		return io.NopCloser(bytes.NewReader(s.index)), nil
	}

	body, err := s.ReadOnlyStorage.Fetch(ctx, desc)
	if err != nil {
		return nil, fmt.Errorf("read layout blob: %w", err)
	}

	return body, nil
}

func decodeIndex(data []byte) (ocispec.Index, error) {
	if len(data) > maxOCIJSON {
		return ocispec.Index{}, errOCI
	}

	var index ocispec.Index
	if err := json.Unmarshal(data, &index); err != nil {
		return ocispec.Index{}, fmt.Errorf("decode index: %w", err)
	}

	if index.SchemaVersion != 2 || len(index.Manifests) == 0 {
		return ocispec.Index{}, errOCI
	}

	return index, nil
}

// VerifyImage checks every selected platform and the complete content by digest.
func (r *Registry) VerifyImage(ctx context.Context, repo, hash string, platform imagePlatform) error {
	src, err := r.repository(repo)
	if err != nil {
		return err
	}

	return verifyOCI(ctx, src, hash, platform)
}

func verifyOCI(ctx context.Context, src oras.ReadOnlyTarget, hash string, platform imagePlatform) error {
	if !validDigest(hash) {
		return errOCI
	}

	root, err := resolveOCI(ctx, src, hash)
	if err != nil {
		return err
	}

	// Buildx can emit a bare manifest or an index with provenance for one platform.
	if root.MediaType == ocispec.MediaTypeImageManifest && platform != "" {
		return verifyPlatforms(ctx, src, []ocispec.Descriptor{root}, platform)
	}

	entries, err := imageIndex(ctx, src, root)
	if err != nil {
		return err
	}

	return verifyPlatforms(ctx, src, entries, platform)
}

func imageIndex(ctx context.Context, src content.Fetcher, root ocispec.Descriptor) ([]ocispec.Descriptor, error) {
	if root.MediaType != ocispec.MediaTypeImageIndex {
		return nil, errOCI
	}

	data, err := fetchJSON(ctx, src, root)
	if err != nil {
		return nil, err
	}

	index, err := decodeIndex(data)
	if err != nil {
		return nil, err
	}

	for _, entry := range index.Manifests {
		p := entry.Platform
		if p == nil || (attestation(entry) && (p.OS != attestationPlatform || p.Architecture != attestationPlatform)) {
			return nil, errOCI
		}
	}

	return index.Manifests, nil
}

func verifyPlatforms(ctx context.Context, src content.Fetcher, images []ocispec.Descriptor, want imagePlatform) error {
	seen := make(map[string]bool)
	platforms := make(map[string]bool)

	for _, entry := range images {
		manifest, err := readManifest(ctx, src, entry)
		if err != nil {
			return err
		}

		if err := verifyConfig(ctx, src, entry, manifest.Config, platforms); err != nil {
			return err
		}

		for _, layer := range manifest.Layers {
			if !seen[layer.Digest.String()] {
				if err := streamLayer(ctx, src, layer, io.Discard); err != nil {
					return err
				}

				seen[layer.Digest.String()] = true
			}
		}
	}

	if targets := want.targets(); len(targets) == 0 || !sameNames(platforms, targets) {
		return fmt.Errorf("%w: expected release platforms %v", errOCI, targets)
	}

	return nil
}

func attestation(entry ocispec.Descriptor) bool {
	return entry.Annotations["vnd.docker.reference.type"] == "attestation-manifest"
}

func verifyConfig(
	ctx context.Context, src content.Fetcher, entry, config ocispec.Descriptor, platforms map[string]bool,
) error {
	data, err := fetchJSON(ctx, src, config)
	if err != nil {
		return err
	}

	if attestation(entry) {
		return nil
	}

	var image ocispec.Image
	if err := json.Unmarshal(data, &image); err != nil {
		return fmt.Errorf("decode config: %w", err)
	}

	if p := entry.Platform; p != nil && (image.OS != p.OS || image.Architecture != p.Architecture) {
		return errOCI
	}

	name := image.OS + "/" + image.Architecture
	if image.OS != "linux" || platforms[name] {
		return errOCI
	}

	platforms[name] = true

	return verifyLabels(&image)
}

func verifyLabels(image *ocispec.Image) error {
	for _, name := range []string{"title", "description", "authors", "licenses"} {
		if strings.TrimSpace(image.Config.Labels["org.opencontainers.image."+name]) == "" {
			return fmt.Errorf("%w: missing %s for %s", errOCI, name, image.Architecture)
		}
	}

	return nil
}
