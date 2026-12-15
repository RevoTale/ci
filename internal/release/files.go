package release

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/RevoTale/ci/internal/candidate"
)

const fileDecision = "build+test:artifact-v1"

// Restore checks the entire file set with read-only credentials before running
// any project commands. One build task produces all declared files.
func (c Cycle) Restore(ctx context.Context) error {
	if len(c.Files) == 0 || c.Environment == "" {
		return errInput
	}

	source, err := c.revision(ctx)
	if err != nil {
		return err
	}

	tag, _, err := releaseNotes()
	if err != nil {
		return err
	}

	_, hash, err := c.recoverFiles(ctx, source, tag)
	if err != nil {
		return err
	}

	if err = candidate.Write(fileDecision, hash); err != nil {
		return fmt.Errorf("plan file build: %w", err)
	}

	return nil
}

// RunFiles runs in a separate step without registry or forge credentials.
func RunFiles(ctx context.Context) error {
	hash, err := candidate.Read(fileDecision)
	if err != nil {
		return fmt.Errorf("read file decision: %w", err)
	}

	if hash != "" {
		log.Print("Reusing verified candidate files")

		return nil
	}

	cmd := exec.CommandContext(ctx, "task", "build", "test:artifact")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr

	if err = cmd.Run(); err != nil {
		return fmt.Errorf("build and test files: %w", err)
	}

	return nil
}

func (c Cycle) collectFiles(ctx context.Context, plan *Manifest) error {
	expected, err := candidate.Read(fileDecision)
	if err != nil {
		return fmt.Errorf("seal files: %w", err)
	}

	files, hash, err := c.recoverFiles(ctx, plan.Source, plan.Version)
	if err != nil {
		return err
	}

	if hash != expected {
		return errOCITag
	}

	if hash == "" {
		return c.uploadFiles(ctx, plan)
	}

	plan.Files = files

	return nil
}

// Recheck the protected record, every tag and the actual bytes at seal time.
func (c Cycle) recoverFiles(ctx context.Context, source Source, tag string) (map[string]File, string, error) {
	files, sealed, err := c.fileProof(ctx, source, tag)
	if err != nil {
		return nil, "", err
	}

	ready, err := c.resolveFiles(ctx, files, sealed)
	if err != nil || !ready {
		return nil, "", err
	}

	if _, err = c.restoreFiles(ctx, Manifest{Files: files}); err != nil {
		return nil, "", err
	}

	raw, err := json.Marshal(files)
	if err != nil {
		return nil, "", fmt.Errorf("encode recovered files: %w", err)
	}

	return files, fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), nil
}

func (c Cycle) resolveFiles(ctx context.Context, files map[string]File, sealed bool) (bool, error) {
	ready := true

	for _, path := range c.Files {
		if !filepath.IsLocal(path) {
			return false, errInput
		}

		hash, err := c.Store.Resolve(ctx, fileRepo(path), candidatePrefix+c.Commit)
		if err != nil {
			return false, err
		}

		file := files[path]
		if sealed && (hash == "" || file.Digest != hash) {
			return false, errOCITag
		}

		switch {
		case hash == "":
			ready = false
		case !validDigest("sha256:" + file.SHA256):
			return false, errPlan
		default:
			file.Digest = hash
			files[path] = file
		}
	}

	return ready, nil
}

func (c Cycle) fileProof(ctx context.Context, source Source, tag string) (map[string]File, bool, error) {
	hash, err := c.Store.Resolve(ctx, planRepo, candidatePrefix+c.Commit)
	if err != nil {
		return nil, false, err
	}

	if hash != "" {
		plan, err := priorManifest(ctx, c.Store, hash)
		if err != nil || !c.matches(plan, source, tag) {
			return nil, false, errors.Join(errPlan, err)
		}

		return plan.Files, true, nil
	}

	files, err := c.unsealedProof(ctx, source, tag)

	return files, false, err
}

func (c Cycle) unsealedProof(ctx context.Context, source Source, tag string) (map[string]File, error) {
	key, err := c.fileKey(source, tag)
	if err != nil {
		return nil, err
	}

	raw, err := c.Store.Get(ctx, checkRepository, key)
	if err != nil || raw == nil {
		return nil, err
	}

	var files map[string]File
	if err = json.Unmarshal(raw, &files); err != nil || !sameNames(files, c.Files) {
		return nil, errors.Join(errPlan, err)
	}

	return files, nil
}

func (c Cycle) fileKey(source Source, tag string) (string, error) {
	raw, err := json.Marshal([]any{fileDecision, source, tag, c.Environment, runtime.GOOS, runtime.GOARCH, c.Files})
	if err != nil {
		return "", fmt.Errorf("encode file build inputs: %w", err)
	}

	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

// Persist the tested SHA-256 values first so even a lost last upload response
// can be recovered. A partial retry cannot silently mix different builds.
func (c Cycle) uploadFiles(ctx context.Context, plan *Manifest) error {
	if err := c.recordFileHashes(ctx, plan); err != nil {
		return err
	}

	for path, file := range plan.Files {
		digest, err := c.Store.PushFile(ctx, fileRepo(path), candidatePrefix+c.Commit, path)
		if err != nil {
			return err
		}

		file.Digest = digest
		plan.Files[path] = file
	}

	return nil
}

func (c Cycle) recordFileHashes(ctx context.Context, plan *Manifest) error {
	key, err := c.fileKey(plan.Source, plan.Version)
	if err != nil {
		return err
	}

	for _, path := range c.Files {
		hash, err := fileHash(path)
		if err != nil {
			return err
		}

		plan.Files[path] = File{SHA256: hash}
	}

	raw, err := json.Marshal(plan.Files)
	if err != nil {
		return fmt.Errorf("encode tested files: %w", err)
	}

	_, err = c.Store.Put(ctx, checkRepository, key, raw)

	return err
}

func fileHash(path string) (string, error) {
	file, err := os.OpenInRoot(".", path)
	if err != nil {
		return "", fmt.Errorf("open artifact: %w", err)
	}
	defer closeReadOnly(file)

	layer, err := fileLayer(file)
	if err != nil {
		return "", err
	}

	return layer.Digest.Encoded(), nil
}
