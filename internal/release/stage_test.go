package release

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/RevoTale/ci/internal/candidate"
)

const stageName = "buildx"

type stageStore struct {
	hash, sealed      string
	verifyErr         error
	receipt           checkRecord
	verified, uploads int
}

func (s *stageStore) Resolve(_ context.Context, repo, tag string) (string, error) {
	if tag != candidatePrefix+head {
		return "", errUnverified
	}

	if repo == planRepo {
		return s.sealed, nil
	}

	return s.hash, nil
}

func (s *stageStore) Get(_ context.Context, repo, key string) ([]byte, error) {
	if repo != checkRepository || key != s.receipt.tag {
		return nil, nil
	}

	return s.receipt.data, nil
}

func (s *stageStore) VerifyImage(_ context.Context, _ string, hash string, _ imagePlatform) error {
	if hash != s.hash {
		return errOCI
	}

	s.verified++

	return s.verifyErr
}

func (s *stageStore) publishLayout(_ context.Context, build imageBuild, path string) (string, error) {
	if path != ".uci/layout" || s.hash != "" {
		return "", errOCI
	}

	s.uploads++
	s.hash = retiredHash

	var err error

	s.receipt, err = build.record(s.hash)

	return s.hash, err
}

func stageFixture(t *testing.T, name string) imageBuild {
	t.Helper()
	prepareCheckWorkspace(t)
	t.Setenv("CI_REPO", testRepo)
	t.Setenv(checkBranch, "next-release/main")
	t.Setenv(checkCommit, head)

	return imageBuild{Name: name, Version: githubTag, Environment: checkEnv,
		Source: Source{Repo: testRepo, Base: testBase, HeadSHA: head, Tree: githubTree, Number: 15}}
}

// Each attempt starts from a clean Woodpecker workspace, sharing only OCI state.
func attempt(t *testing.T, store *stageStore, name string, want string) {
	t.Helper()

	build := stageFixture(t, name)
	if err := build.preflight(t.Context(), store); err != nil {
		t.Fatal(err)
	}

	digest, err := candidate.Read(name)
	if err != nil || digest != want {
		t.Fatalf("decision for %s = %q, %v", name, digest, err)
	}

	if err = build.stage(t.Context(), store); err != nil {
		t.Fatal(err)
	}
}

func TestIndependentImageRetries(t *testing.T) {
	t.Setenv("CI_PIPELINE_RERUNS", "0")

	base, wrapper := &stageStore{}, &stageStore{}
	attempt(t, base, retiredImage, "")

	// The wrapper failed before staging. Only the wrapper must build again.
	t.Setenv("CI_PIPELINE_RERUNS", "1")
	attempt(t, base, retiredImage, retiredHash)
	attempt(t, wrapper, stageName, "")

	// Both products exist when smoke fails.
	t.Setenv("CI_PIPELINE_RERUNS", "2")
	attempt(t, base, retiredImage, retiredHash)
	attempt(t, wrapper, stageName, retiredHash)

	if base.uploads != 1 || wrapper.uploads != 1 || base.verified != 3 || wrapper.verified != 2 {
		t.Fatalf("unexpected stage calls: base=%+v wrapper=%+v", base, wrapper)
	}
}

func TestBuildPlatformSelection(t *testing.T) {
	t.Setenv("CI_PIPELINE_RERUNS", "0")

	for platform, want := range map[imagePlatform]string{
		"": "linux/arm64,linux/amd64", linuxAMD64: linuxAMD64, linuxARM64: linuxARM64,
	} {
		build := stageFixture(t, stageName)
		build.ImagePlatform = platform

		if err := build.preflight(t.Context(), &stageStore{}); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(".uci/version.env")
		if err != nil || !strings.HasSuffix(string(data), "\nPLUGIN_PLATFORMS="+want+"\n") {
			t.Fatalf("preflight for %q produced %q, %v", platform, data, err)
		}
	}
}

func TestImageRetryBindsReleasePlatform(t *testing.T) {
	t.Setenv("CI_PIPELINE_RERUNS", "0")

	store := &stageStore{}
	build := stageFixture(t, stageName)
	build.ImagePlatform = linuxAMD64

	if err := build.preflight(t.Context(), store); err != nil {
		t.Fatal(err)
	}

	if err := build.stage(t.Context(), store); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CI_PIPELINE_RERUNS", "1")

	for _, platform := range []imagePlatform{"", linuxARM64} {
		retry := stageFixture(t, stageName)
		retry.ImagePlatform = platform

		if err := retry.preflight(t.Context(), store); !errors.Is(err, errPlan) {
			t.Fatalf("reused an AMD64 build for %q: %v", platform, err)
		}
	}
}

func TestPreflightRequiresReceiptAndVerifiedContent(t *testing.T) {
	t.Setenv(checkPipeline, "101")

	build := stageFixture(t, stageName)

	store := &stageStore{hash: retiredHash}
	if err := build.preflight(t.Context(), store); !errors.Is(err, errPlan) {
		t.Fatalf("accepted unverified image: %v", err)
	}

	receipt, err := build.record(retiredHash)
	if err != nil {
		t.Fatal(err)
	}

	store.receipt = receipt
	store.verifyErr = errOCI

	if err = build.preflight(t.Context(), store); !errors.Is(err, errOCI) {
		t.Fatalf("accepted incomplete content: %v", err)
	}

	if _, err = candidate.Read(stageName); err == nil {
		t.Fatal("failed preflight left a decision")
	}
}

func TestPreflightNeverRebuildsSealedCandidate(t *testing.T) {
	t.Setenv(checkPipeline, "103")

	build := stageFixture(t, stageName)
	store := &stageStore{sealed: retiredHash}

	if err := build.preflight(t.Context(), store); !errors.Is(err, errPlan) {
		t.Fatalf("rebuilding a sealed candidate: %v", err)
	}
}

func TestStageRechecksAfterPreflight(t *testing.T) {
	t.Setenv(checkPipeline, "102")

	build := stageFixture(t, stageName)

	receipt, err := build.record(retiredHash)
	if err != nil {
		t.Fatal(err)
	}

	store := &stageStore{hash: retiredHash, receipt: receipt}
	if err = build.preflight(t.Context(), store); err != nil {
		t.Fatal(err)
	}

	store.hash = ""
	if err = build.stage(t.Context(), store); !errors.Is(err, errOCITag) || store.uploads != 0 {
		t.Fatalf("replaced missing tag: %v", err)
	}

	store.hash = retiredHash
	build.Environment = "different-toolchain"

	if err = build.stage(t.Context(), store); !errors.Is(err, errPlan) {
		t.Fatalf("reused after changing environment: %v", err)
	}
}
