package release

import (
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

	records, err := checkRecords(testRepo, githubTree, checkEnv)
	if err != nil || len(records) != 2 || records[0].tag == records[1].tag {
		t.Fatalf("expected distinct lint and unit records, got %v, %v", records, err)
	}

	for _, input := range [][3]string{
		{testRepo, githubTree, checkEnv},
		{"different/repo", githubTree, checkEnv},
		{testRepo, later, checkEnv},
		{testRepo, githubTree, "digest-2"},
	} {
		got, err := checkRecords(input[0], input[1], input[2])
		if err != nil {
			t.Fatal(err)
		}

		for i, record := range records {
			if (got[i].tag == record.tag) != (input == [3]string{testRepo, githubTree, checkEnv}) {
				t.Fatalf("unexpected reuse for %v", input)
			}
		}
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

	if err := client.PlanChecks(t.Context(), nil, merge, githubTree, checkEnv); err != nil {
		t.Fatal(err)
	}

	if !skipCheck(checkLint) || !skipCheck(checkUnit) || !errors.Is(freshCheckPlan(), errUnverified) {
		t.Fatal("expected both check markers and rejection of pre-existing markers")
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
	t.Parallel()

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
