package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
)

const (
	maxOCIJSON = 4 << 20
	assetMode  = 0o600
	recordType = "application/vnd.revotale.uci.record.v1+json"
	fileType   = "application/octet-stream"
)

// Put writes a bounded JSON record, keeping a previous successful result immutable.
func (r *Registry) Put(ctx context.Context, repo, tag string, data []byte) (string, error) {
	if len(data) > maxOCIJSON || !json.Valid(data) {
		return "", errOCI
	}

	dst, err := r.repository(repo)
	if err != nil {
		return "", err
	}

	return putArtifact(ctx, dst, tag, content.NewDescriptorFromBytes(recordType, data), bytes.NewReader(data))
}

func putArtifact(
	ctx context.Context, dst oras.Target, tag string, layer ocispec.Descriptor, data io.Reader,
) (string, error) {
	if !validOCITag(tag) {
		return "", errOCI
	}

	current, err := resolveOCI(ctx, dst, tag)
	if err != nil {
		return "", err
	}

	if current.Digest != "" {
		existing, err := artifactLayer(ctx, dst, current, layer.MediaType)
		if err != nil {
			return "", err
		}

		if !content.Equal(existing, layer) ||
			existing.Annotations[ocispec.AnnotationTitle] != layer.Annotations[ocispec.AnnotationTitle] {
			return "", fmt.Errorf("%w: %s", errOCITag, tag)
		}

		return current.Digest.String(), nil
	}

	if err := dst.Push(ctx, layer, data); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return "", fmt.Errorf("push layer: %w", err)
	}

	return tagArtifact(ctx, dst, tag, layer)
}

func tagArtifact(ctx context.Context, dst oras.Target, tag string, layer ocispec.Descriptor) (string, error) {
	opts := oras.PackManifestOptions{Layers: []ocispec.Descriptor{layer}}

	desc, err := oras.PackManifest(ctx, dst, oras.PackManifestVersion1_1, layer.MediaType, opts)
	if err != nil {
		return "", fmt.Errorf("pack artifact: %w", err)
	}

	if err = dst.Tag(ctx, desc, tag); err != nil {
		return "", fmt.Errorf("tag artifact: %w", err)
	}

	current, err := resolveOCI(ctx, dst, tag)
	if err != nil {
		return "", err
	}

	if desc.Digest != current.Digest {
		return "", errOCITag
	}

	return desc.Digest.String(), nil
}

// Get fetches a record by tag or digest. Only an absent tag returns nil, nil.
func (r *Registry) Get(ctx context.Context, repo, ref string) ([]byte, error) {
	src, err := r.repository(repo)
	if err != nil {
		return nil, err
	}

	return getRecord(ctx, src, ref)
}

func getRecord(ctx context.Context, src oras.ReadOnlyTarget, ref string) ([]byte, error) {
	desc, err := resolveOCI(ctx, src, ref)
	if err != nil || desc.Digest == "" {
		return nil, err
	}

	layer, err := artifactLayer(ctx, src, desc, recordType)
	if err != nil {
		return nil, err
	}

	return fetchJSON(ctx, src, layer)
}

func fetchJSON(ctx context.Context, src content.Fetcher, desc ocispec.Descriptor) ([]byte, error) {
	if desc.Size <= 0 || desc.Size > maxOCIJSON || !validDigest(desc.Digest.String()) {
		return nil, errOCI
	}

	data, err := content.FetchAll(ctx, src, desc)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", desc.Digest, err)
	}

	if !json.Valid(data) {
		return nil, errOCI
	}

	return data, nil
}

func artifactLayer(
	ctx context.Context, src content.Fetcher, desc ocispec.Descriptor, kind string,
) (ocispec.Descriptor, error) {
	manifest, err := readManifest(ctx, src, desc)
	if err != nil {
		return ocispec.Descriptor{}, err
	}

	if manifest.ArtifactType != kind || len(manifest.Layers) != 1 || manifest.Layers[0].MediaType != kind {
		return ocispec.Descriptor{}, errOCI
	}

	return manifest.Layers[0], nil
}

func readManifest(ctx context.Context, src content.Fetcher, desc ocispec.Descriptor) (ocispec.Manifest, error) {
	data, err := fetchJSON(ctx, src, desc)
	if err != nil {
		return ocispec.Manifest{}, err
	}

	var manifest ocispec.Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return ocispec.Manifest{}, fmt.Errorf("decode manifest: %w", err)
	}

	if manifest.SchemaVersion != 2 || manifest.MediaType != ocispec.MediaTypeImageManifest || manifest.Layers == nil {
		return ocispec.Manifest{}, errOCI
	}

	return manifest, nil
}

// PushFile uploads a regular file as a single OCI layer, without building an image.
func (r *Registry) PushFile(ctx context.Context, repo, tag, path string) (string, error) {
	dst, err := r.repository(repo)
	if err != nil {
		return "", err
	}

	file, err := os.OpenInRoot(".", path)
	if err != nil {
		return "", fmt.Errorf("open asset: %w", err)
	}
	defer closeReadOnly(file)

	layer, err := fileLayer(file)
	if err != nil {
		return "", err
	}

	layer.Annotations = map[string]string{ocispec.AnnotationTitle: filepath.Base(path)}

	// The HTTP transport closes the request body. Keep ownership of file here.
	return putArtifact(ctx, dst, tag, layer, io.NewSectionReader(file, 0, layer.Size))
}

func fileLayer(file *os.File) (ocispec.Descriptor, error) {
	info, err := file.Stat()
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("stat asset: %w", err)
	}

	if !info.Mode().IsRegular() {
		return ocispec.Descriptor{}, errOCI
	}

	hash, err := digest.FromReader(io.NewSectionReader(file, 0, info.Size()))
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("hash asset: %w", err)
	}

	return ocispec.Descriptor{MediaType: fileType, Size: info.Size(), Digest: hash}, nil
}

// PullFile writes only to the caller's local path and verifies the approved file hash.
func (r *Registry) PullFile(ctx context.Context, repo, ref, path, hash string) error {
	if !validDigest(ref) || !validDigest("sha256:"+hash) || !filepath.IsLocal(path) {
		return errOCI
	}

	src, err := r.repository(repo)
	if err != nil {
		return err
	}

	desc, err := resolveOCI(ctx, src, ref)
	if err != nil {
		return err
	}

	layer, err := artifactLayer(ctx, src, desc, fileType)
	if err != nil {
		return err
	}

	if layer.Digest.String() != "sha256:"+hash || layer.Size < 0 {
		return errOCI
	}

	return pullLayer(ctx, src, path, layer)
}

func pullLayer(ctx context.Context, src content.Fetcher, path string, layer ocispec.Descriptor) error {
	root, err := os.OpenRoot(".")
	if err != nil {
		return fmt.Errorf("open workspace: %w", err)
	}
	defer closeReadOnly(root)

	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, assetMode)
	if errors.Is(err, os.ErrExist) {
		return checkLocalAsset(root, path, layer)
	}

	if err != nil {
		return fmt.Errorf("open asset: %w", err)
	}

	if err := errors.Join(streamLayer(ctx, src, layer, file), file.Close()); err != nil {
		return fmt.Errorf("download asset: %w", errors.Join(err, root.Remove(path)))
	}

	return nil
}

func checkLocalAsset(root *os.Root, path string, layer ocispec.Descriptor) error {
	file, err := root.Open(path)
	if err != nil {
		return fmt.Errorf("open existing file: %w", err)
	}
	defer closeReadOnly(file)

	local, err := fileLayer(file)
	if err != nil {
		return err
	}

	if !content.Equal(local, layer) {
		return errOCI
	}

	return nil
}

func streamLayer(ctx context.Context, src content.Fetcher, layer ocispec.Descriptor, dst io.Writer) error {
	if !validDigest(layer.Digest.String()) || layer.Size < 0 {
		return errOCI
	}

	body, err := src.Fetch(ctx, layer)
	if err != nil {
		return fmt.Errorf("fetch layer: %w", err)
	}
	defer closeReadOnly(body)

	verified := content.NewVerifyReader(body, layer)
	if _, err := io.Copy(dst, verified); err != nil {
		return fmt.Errorf("stream layer: %w", err)
	}

	if err := verified.Verify(); err != nil {
		return fmt.Errorf("verify layer: %w", err)
	}

	return nil
}
