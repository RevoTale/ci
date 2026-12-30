package release

import (
	"errors"
	"os"
	"testing"
)

func TestUntrustedEventsCannotRelease(t *testing.T) {
	prepareCheckWorkspace(t)
	t.Setenv("CI_COMMIT_REF", "refs/heads/main")

	for _, event := range []string{"pull_request", "manual", "cron", "pull_request_closed"} {
		t.Setenv("CI_PIPELINE_EVENT", event)

		for _, step := range []string{mainStep, publishStep, sealStep, retireStep, planStep, recordStep,
			snapshotStep, stageStep, preflightStep, restoreStep, filesStep} {
			if allowedStep(step) {
				t.Fatalf("%s allowed on %s", step, event)
			}
		}
	}
}

func TestProtectedEvents(t *testing.T) {
	prepareCheckWorkspace(t)
	t.Setenv("CI_COMMIT_REF", "refs/heads/main")

	if !allowedStep(mainStep) || allowedStep(publishStep) || allowedStep(stageStep) {
		t.Fatal("incorrect main operations")
	}

	t.Setenv(checkBranch, "next-release/main")
	t.Setenv("CI_COMMIT_REF", "refs/heads/next-release/main")

	if allowedStep(mainStep) || allowedStep(publishStep) || !allowedStep(sealStep) || !allowedStep(stageStep) {
		t.Fatal("incorrect release branch operations")
	}
}

func TestProtectedOperations(t *testing.T) {
	prepareCheckWorkspace(t)
	t.Setenv("CI_PIPELINE_EVENT", "push")

	for _, step := range []string{planStep, recordStep} {
		if validArgs([]string{step}) || validArgs([]string{step, "unknown"}) ||
			!validArgs([]string{step, checkLint}) || !validArgs([]string{step, checkUnit}) {
			t.Fatalf("unexpected arguments for %s", step)
		}
	}

	for _, step := range []string{restoreStep, filesStep, pendingStep, failureStep, retireStep} {
		t.Setenv(checkBranch, testBase)
		t.Setenv("CI_COMMIT_REF", "refs/heads/main")

		if allowedStep(step) {
			t.Fatalf("main may not run %s", step)
		}

		t.Setenv(checkBranch, "next-release/main")
		t.Setenv("CI_COMMIT_REF", "refs/heads/next-release/main")

		if !allowedStep(step) {
			t.Fatalf("candidate push denied %s", step)
		}
	}
}

func TestTagEvent(t *testing.T) {
	prepareCheckWorkspace(t)
	t.Setenv("CI_COMMIT_REF", "refs/heads/main")
	t.Setenv("CI_PIPELINE_EVENT", "tag")
	t.Setenv(tagEnv, githubTag)

	if allowedStep(publishStep) {
		t.Fatal("accepted a tag event with branch ref")
	}

	t.Setenv("CI_COMMIT_REF", "refs/tags/"+githubTag)

	if !allowedStep(publishStep) || allowedStep(mainStep) || allowedStep(stageStep) {
		t.Fatal("tag event may only publish")
	}
}

func TestCandidateMetadata(t *testing.T) {
	prepareCheckWorkspace(t)
	writeCycleNotes(t)
	t.Setenv(checkBranch, "next-release/main")
	t.Setenv("CI_COMMIT_REF", "refs/heads/next-release/main")

	if err := (Cycle{}).snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(".uci/version.env")
	if err != nil || string(data) != "CI_COMMIT_TAG=v0.1.9\nCI_COMMIT_REF=refs/tags/v0.1.9\n" {
		t.Fatalf("unexpected candidate metadata %s, %v", data, err)
	}

	if err = Run(t.Context(), []string{stageStep}); !errors.Is(err, errStep) {
		t.Fatalf("accepted missing image: %v", err)
	}
}

func TestPlatformRequiresSupportedImageTarget(t *testing.T) {
	t.Parallel()

	cfg := settings{ImagePlatform: linuxAMD64}
	if cfg.validate() == nil {
		t.Fatal("accepted an image platform without images")
	}

	cfg.Images = []string{stageName}
	for _, p := range []imagePlatform{linuxAMD64, linuxARM64, ""} {
		cfg.ImagePlatform = p
		if err := cfg.validate(); err != nil {
			t.Errorf("rejected %q: %v", p, err)
		}
	}

	for _, p := range []imagePlatform{testAMD64, "linux/arm", "linux/amd64\nPLUGIN_DRY_RUN=false", " "} {
		cfg.ImagePlatform = p
		if cfg.validate() == nil {
			t.Errorf("accepted invalid platform %q", p)
		}
	}
}

func TestImageSnapshot(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"buildx": retiredHash}
	if verifiedSnapshot(want) {
		t.Fatal("accepted missing snapshot")
	}

	if err := os.WriteFile(snapshotPath, []byte(`{"buildx":"`+retiredHash+`"}`), assetMode); err != nil {
		t.Fatal(err)
	}

	if !verifiedSnapshot(want) || verifiedSnapshot(map[string]string{"buildx": "changed"}) {
		t.Fatal("candidate changed during smoke")
	}
}
