package buildx

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/RevoTale/ci/internal/candidate"
	"github.com/urfave/cli/v3"
)

const (
	testImage = "base"
	imageKey  = "PLUGIN_UCI_IMAGE"
	eventKey  = "CI_PIPELINE_EVENT"
)

func decision(t *testing.T, digest string) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("CI_REPO", "RevoTale/ci")
	t.Setenv("CI_REPO_DEFAULT_BRANCH", "main")
	t.Setenv("CI_COMMIT_BRANCH", "next-release/main")
	t.Setenv(eventKey, "push")
	t.Setenv("CI_COMMIT_SHA", strings.Repeat("a", 40))
	t.Setenv("CI_PIPELINE_NUMBER", "101")
	t.Setenv("CI_PIPELINE_RERUNS", "2")
	t.Setenv(imageKey, testImage)

	if err := os.Mkdir(".uci", 0o700); err != nil {
		t.Fatal(err)
	}

	if err := candidate.Write(testImage, digest); err != nil {
		t.Fatal(err)
	}
}

func TestReuseGuardsBothBuildActions(t *testing.T) {
	t.Setenv("PLUGIN_DRY_RUN", "true")
	decision(t, "sha256:"+strings.Repeat("b", 64))

	for _, target := range []string{"artifact-test", "release"} {
		t.Setenv("PLUGIN_TARGET", target)

		if calls := runGuarded(t); calls != 0 {
			t.Fatalf("ran %s on validated hit", target)
		}
	}

	t.Setenv(eventKey, "pull_request")

	if calls := runGuarded(t); calls != 1 {
		t.Fatal("a PR skipped the build")
	}
}

func runGuarded(t *testing.T) int {
	t.Helper()

	hash, err := reuseDigest()
	if err != nil {
		t.Fatal(err)
	}

	calls := 0
	adapter := newWrapper()
	adapter.upstream.App.Action = func(context.Context, *cli.Command) error {
		calls++

		return nil
	}
	adapter.guard(hash)

	args := append([]string{"plugin-docker-buildx"}, metadataArgs("example")...)
	if err = adapter.upstream.App.Run(t.Context(), args); err != nil {
		t.Fatal(err)
	}

	return calls
}

func TestMissAndStaleDecision(t *testing.T) {
	t.Setenv("PLUGIN_DRY_RUN", "true")
	decision(t, "")

	if calls := runGuarded(t); calls != 1 {
		t.Fatal("cache miss skipped the upstream action")
	}

	t.Setenv(imageKey, "another")

	if _, err := reuseDigest(); err == nil {
		t.Fatal("accepted another image")
	}

	t.Setenv(imageKey, testImage)
	t.Setenv("CI_PIPELINE_RERUNS", "3")

	if _, err := reuseDigest(); err == nil {
		t.Fatal("accepted a previous attempt")
	}
}

func TestReuseRequiresMetadata(t *testing.T) {
	t.Setenv("PLUGIN_TITLE", "")
	decision(t, "sha256:"+strings.Repeat("c", 64))

	hash, err := reuseDigest()
	if err != nil {
		t.Fatal(err)
	}

	adapter := newWrapper()
	adapter.guard(hash)

	args := append([]string{"plugin-docker-buildx"}, metadataArgs("example")...)
	args[2] = " "

	if err = adapter.upstream.App.Run(t.Context(), args); err == nil {
		t.Fatal("reused a build with empty title")
	}
}
