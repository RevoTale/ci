package release

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

const (
	checkOrigin = "https://ci.example.test"
	checkURL    = checkOrigin + "/repos/4/pipeline/90/3"
	checkBot    = "woodpecker-bot"
	checkEnv    = "digest-1"
)

func TestCheckKeys(t *testing.T) {
	t.Parallel()

	record, err := checkResult(testRepo, githubTree, checkEnv, checkLint)
	if err != nil {
		t.Fatal(err)
	}

	for _, input := range [][4]string{
		{testRepo, githubTree, checkEnv, checkLint},
		{"different/repo", githubTree, checkEnv, checkLint},
		{testRepo, later, checkEnv, checkLint},
		{testRepo, githubTree, "digest-2", checkLint},
		{testRepo, githubTree, checkEnv, checkUnit},
	} {
		got, err := checkResult(input[0], input[1], input[2], input[3])
		if err != nil {
			t.Fatal(err)
		}

		if (got.tag == record.tag) != (input == [4]string{testRepo, githubTree, checkEnv, checkLint}) {
			t.Fatalf("unexpected reuse for %v", input)
		}
	}
}

type passedChecks map[string][]byte

func (store passedChecks) Get(_ context.Context, repo, tag string) ([]byte, error) {
	return store[repo+"/"+tag], nil
}

func (store passedChecks) Put(_ context.Context, repo, tag string, data []byte) (string, error) {
	store[repo+"/"+tag] = data

	return tag, nil
}

func TestRetryReusesOnlyTheSuccessfulCheck(t *testing.T) {
	t.Setenv("CI_PIPELINE_RERUNS", "1")
	prepareCheckWorkspace(t)

	client := githubFixture(t)
	store := make(passedChecks)

	if err := client.RecordCheck(t.Context(), store, merge, githubTree, checkEnv, checkLint); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{checkUnit, checkLint} {
		prepareCheckWorkspace(t)
		t.Setenv(checkBranch, "next-release/main")
		t.Setenv("CI_PIPELINE_RERUNS", "1")

		if err := client.PlanCheck(t.Context(), store, merge, githubTree, checkEnv, name); err != nil {
			t.Fatal(err)
		}

		if skipCheck(name) != (name == checkLint) {
			t.Fatalf("wrong decision after a failed unit job for %s", name)
		}
	}
}

func TestMainRetryUsesProtectedRecordWithoutGitHub(t *testing.T) {
	prepareCheckWorkspace(t)

	client := githubFixture(t) // Any GitHub request fails the test.
	store := make(passedChecks)

	if err := client.RecordCheck(t.Context(), store, merge, githubTree, checkEnv, checkLint); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CI_PIPELINE_RERUNS", "1")

	if err := client.PlanCheck(t.Context(), store, merge, githubTree, checkEnv, checkLint); err != nil {
		t.Fatal(err)
	}

	if !skipCheck(checkLint) || skipCheck(checkUnit) {
		t.Fatal("expected reuse of lint only")
	}
}

func TestCannotCertifyUnknownOrUntrustedChecks(t *testing.T) {
	prepareCheckWorkspace(t)

	client := githubFixture(t)
	store := make(passedChecks)
	err := client.RecordCheck(t.Context(), store, merge, githubTree, checkEnv, "unknown")

	if !errors.Is(err, errInput) {
		t.Fatalf("accepted unknown check: %v", err)
	}

	t.Setenv("CI_PIPELINE_EVENT", "pull_request")
	err = client.RecordCheck(t.Context(), store, merge, githubTree, checkEnv, checkUnit)

	if !errors.Is(err, errUnverified) || len(store) != 0 {
		t.Fatalf("untrusted check wrote a result: %v", err)
	}
}

func TestCheckStatus(t *testing.T) {
	t.Setenv("CI_SYSTEM_URL", checkOrigin)
	t.Setenv("CI_REPO_ID", "4")
	t.Setenv(checkOwner, checkBot)

	success := checkStatus{Context: checkContext, State: "success", TargetURL: checkURL}
	success.Creator.Login = checkBot

	if !trustedValidation([]checkStatus{success}) {
		t.Fatal("rejected valid status")
	}

	other, pending := success, success
	other.Creator.Login = "other"
	pending.State = "pending"

	if trustedValidation([]checkStatus{other}) || trustedValidation([]checkStatus{pending, success}) {
		t.Fatal("accepted another author or stale success")
	}

	pending.Context = strings.ToUpper(checkContext)
	if trustedValidation([]checkStatus{pending, success}) {
		t.Fatal("reused a stale success after the same check restarted with different casing")
	}

	t.Setenv(checkOwner, "")

	if trustedValidation([]checkStatus{success}) {
		t.Fatal("accepted status with no trusted creator")
	}
}

func TestCheckTarget(t *testing.T) {
	t.Setenv("CI_SYSTEM_URL", checkOrigin)
	t.Setenv("CI_REPO_ID", "4")

	for _, target := range []string{
		checkURL + "?x=1", "https://evil.test" + checkURL, checkOrigin + "/repos/5/pipeline/90/3",
	} {
		if trustedTarget(target) {
			t.Errorf("trusted %q", target)
		}
	}
}

func prepareCheckWorkspace(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("CI_REPO_DEFAULT_BRANCH", testBase)
	t.Setenv(checkBranch, testBase)
	t.Setenv("CI_PIPELINE_EVENT", "push")
	t.Setenv(checkCommit, merge)
	t.Setenv(checkPipeline, "97")
	t.Setenv("CI_SYSTEM_URL", checkOrigin)
	t.Setenv("CI_REPO_ID", "4")
	t.Setenv(checkOwner, checkBot)

	if err := os.Mkdir(".uci", 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestPlanVerifiedMerge(t *testing.T) {
	prepareCheckWorkspace(t)

	pull := strings.Replace(githubClosed, "next-release/main", "feature", 1)
	client := githubFixture(t,
		githubGet("/commits/"+merge+"/pulls", "["+pull+"]"),
		githubGet("/pulls/15", pull),
		githubGet("/git/commits/"+head, `{"sha":"`+head+`","tree":{"sha":"`+githubTree+`"}}`),
		githubGet("/commits/"+head+"/statuses", `[{"creator":{"login":"`+checkBot+`"},"target_url":"`+
			checkURL+`","state":"success","context":"`+checkContext+`"}]`),
	)

	if err := client.PlanCheck(t.Context(), passedChecks{}, merge, githubTree, checkEnv, checkUnit); err != nil {
		t.Fatal(err)
	}

	if skipCheck(checkLint) || !skipCheck(checkUnit) || !errors.Is(freshCheckPlan(), errUnverified) {
		t.Fatal("expected only the requested marker and rejection of pre-existing markers")
	}

	t.Setenv("CI_PIPELINE_EVENT", "pull_request")

	if skipCheck(checkUnit) {
		t.Fatal("PR trusted a marker")
	}

	if err := RunCheck(t.Context(), "unrecognized"); !errors.Is(err, errInput) {
		t.Fatal("unknown task accepted")
	}
}

func TestIgnoreDifferentPRTree(t *testing.T) {
	t.Setenv(checkBranch, testBase)
	t.Setenv(checkOwner, checkBot)

	pull := strings.Replace(githubClosed, "next-release/main", "feature", 1)
	client := githubFixture(t,
		githubGet("/commits/"+merge+"/pulls", "["+pull+"]"),
		githubGet("/pulls/15", pull),
		githubGet("/git/commits/"+head, `{"sha":"`+head+`","tree":{"sha":"`+later+`"}}`),
	)

	if client.checkedPR(t.Context(), merge, githubTree) {
		t.Fatal("accepted a different PR tree")
	}
}
