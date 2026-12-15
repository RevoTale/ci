package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
)

var (
	errOCI        = errors.New("invalid OCI reference or content")
	errOCITag     = errors.New("unexpected OCI tag digest")
	errCredential = errors.New("registry credentials required")
)

// Registry limits a set of credentials to a single registry and namespace.
type Registry struct {
	client *auth.Client
	prefix string
}

// NewRegistry accepts a host/path prefix without a scheme, tag or digest.
func NewRegistry(prefix, user, password string) (*Registry, error) {
	if user == "" || password == "" {
		return nil, errCredential
	}

	ref, err := registry.ParseReference(prefix)
	if err != nil || ref.Reference != "" || ref.String() != prefix {
		return nil, errOCI
	}

	credential := auth.Credential{Username: user, Password: password}

	return &Registry{prefix: prefix, client: &auth.Client{
		Credential: auth.StaticCredential(ref.Registry, credential),
		Cache:      auth.NewCache(),
	}}, nil
}

func validDigest(value string) bool {
	return strings.HasPrefix(value, "sha256:") && digest.Digest(value).Validate() == nil
}

func validOCITag(tag string) bool {
	return (registry.Reference{Reference: tag}).ValidateReferenceAsTag() == nil
}

func resolveOCI(ctx context.Context, target oras.ReadOnlyTarget, ref string) (ocispec.Descriptor, error) {
	if !validOCITag(ref) && !validDigest(ref) {
		return ocispec.Descriptor{}, errOCI
	}

	desc, err := target.Resolve(ctx, ref)
	if errors.Is(err, errdef.ErrNotFound) && validOCITag(ref) {
		return ocispec.Descriptor{}, nil
	}

	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("resolve %s: %w", ref, err)
	}

	if !validDigest(desc.Digest.String()) || (validDigest(ref) && ref != desc.Digest.String()) {
		return ocispec.Descriptor{}, errOCI
	}

	return desc, nil
}

// Resolve returns an empty digest only for a missing tag.
func (r *Registry) Resolve(ctx context.Context, repo, ref string) (string, error) {
	target, err := r.repository(repo)
	if err != nil {
		return "", err
	}

	desc, err := resolveOCI(ctx, target, ref)

	return desc.Digest.String(), err
}

// Promote copies the whole index by digest. Serialize writers for each destination.
func (r *Registry) Promote(ctx context.Context, dest *Registry, repo, hash, tag string) error {
	src, err := r.repository(repo)
	if err != nil {
		return err
	}

	dst, err := dest.repository(repo)
	if err != nil {
		return err
	}

	return copyOCI(ctx, src, dst, hash, tag)
}

func copyOCI(ctx context.Context, src oras.ReadOnlyTarget, dst oras.Target, hash, tag string) error {
	if !validDigest(hash) || !validOCITag(tag) {
		return errOCI
	}

	current, err := resolveOCI(ctx, dst, tag)
	if err != nil {
		return err
	}

	if current.Digest == "" {
		if _, err = oras.Copy(ctx, src, hash, dst, tag, oras.DefaultCopyOptions); err != nil {
			return fmt.Errorf("copy %s to %s: %w", hash, tag, err)
		}

		current, err = resolveOCI(ctx, dst, tag)
		if err != nil {
			return err
		}
	}

	if current.Digest.String() != hash {
		return fmt.Errorf("%w for %s: expected %s, got %s", errOCITag, tag, hash, current.Digest)
	}

	return nil
}

// Archive moves a retired candidate to a fresh retention tag. No digest is deleted.
func (r *Registry) Archive(ctx context.Context, repo, hash, oldTag, obsoleteTag string) error {
	if !strings.HasPrefix(oldTag, "candidate-") || !validOCITag(oldTag) || !strings.HasPrefix(obsoleteTag, "obsolete-") {
		return errOCI
	}

	current, err := r.Resolve(ctx, repo, oldTag)
	if err != nil || current == "" {
		return err
	}

	if current != hash {
		return errOCITag
	}

	if err = r.Promote(ctx, r, repo, hash, obsoleteTag); err != nil {
		return err
	}

	target, err := r.repository(repo)
	if err != nil {
		return err
	}

	return r.untag(ctx, target.Reference, oldTag)
}

func (r *Registry) repository(name string) (*remote.Repository, error) {
	if err := (registry.Reference{Repository: name}).ValidateRepository(); err != nil {
		return nil, fmt.Errorf("repository: %w", err)
	}

	repo, err := remote.NewRepository(r.prefix + "/" + name)
	if err != nil {
		return nil, fmt.Errorf("open repository: %w", err)
	}

	repo.Client = r.client

	return repo, nil
}

func (r *Registry) untag(ctx context.Context, ref registry.Reference, tag string) error {
	ctx = auth.AppendRepositoryScope(ctx, ref, auth.ActionDelete)
	url := "https://" + ref.Host() + "/v2/" + ref.Repository + "/manifests/" + tag

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("request untag: %w", err)
	}

	res, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("untag %s: %w", tag, err)
	}
	defer closeReadOnly(res.Body)

	if res.StatusCode != http.StatusAccepted && res.StatusCode != http.StatusNotFound {
		return fmt.Errorf("%w: deleting tag %s returned %s", errOCITag, tag, res.Status)
	}

	return nil
}

func closeReadOnly(resource io.Closer) {
	if err := resource.Close(); err != nil {
		log.Print("OCI read handle failed to close")
	}
}
