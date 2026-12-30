package release

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const (
	repoReleaseRef = "refs/heads/next-release/main"
	repoMainRef    = "refs/heads/main"
	repoTagRef     = "refs/tags/" + githubTag
)

func repositoryEvent(t *testing.T, ref, workflow string) {
	t.Helper()
	t.Setenv("GITHUB_EVENT_NAME", pushEvent)
	t.Setenv("GITHUB_REPOSITORY", actionsRepo)
	t.Setenv("GITHUB_REF_PROTECTED", "true")
	t.Setenv("GITHUB_WORKFLOW_REF", actionsRepo+"/"+workflow+"@"+ref)
	t.Setenv(eventRef, ref)
	t.Setenv(actionsSHA, head)
	t.Setenv(actionsRunID, "31415926535")
	t.Setenv(actionsAttempt, "2")
}

func TestRepositoryRejectsUntrustedEvents(t *testing.T) {
	t.Setenv("UCI_TOKEN", "")

	for key, value := range map[string]string{
		"GITHUB_ACTIONS": "false", "GITHUB_EVENT_NAME": "workflow_dispatch", "GITHUB_REPOSITORY": "fork/ci",
		"GITHUB_REF_PROTECTED": "false", "GITHUB_WORKFLOW_REF": actionsRepo + "/" + publishFile + "@" + repoReleaseRef,
		actionsSHA: actionsBase, actionsRunID: "0", actionsAttempt: "", eventRef: "refs/heads/topic",
	} {
		t.Setenv("GITHUB_ACTIONS", "true")
		repositoryEvent(t, repoReleaseRef, actionsFile)
		t.Setenv(key, value)

		if (&GitHub{Repo: actionsRepo, Base: actionsBase}).repositoryPush() {
			t.Fatalf("accepted %s=%q", key, value)
		}
	}
}

func TestRecoveryRequiresProtectedTag(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")

	client := &GitHub{Repo: actionsRepo, Base: actionsBase}

	for _, test := range []struct{ ref, file string }{
		{repoMainRef, actionsFile}, {repoReleaseRef, actionsFile}, {repoTagRef, publishFile},
		{repoTagRef, actionsFile}, {"refs/tags/latest", publishFile}, {"refs/heads/v0.1.9", publishFile},
	} {
		repositoryEvent(t, test.ref, test.file)
		t.Setenv("GITHUB_EVENT_NAME", "workflow_dispatch")

		if client.repositoryPush() != (test.ref == repoTagRef && test.file == publishFile) {
			t.Fatalf("incorrect dispatch decision for %s %s", test.ref, test.file)
		}

		t.Setenv("GITHUB_REF_PROTECTED", "false")

		if client.repositoryPush() {
			t.Fatal("allowed recovery on an unprotected ref")
		}
	}
}

func TestRepositoryScope(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")

	for _, test := range []struct{ ref, file string }{
		{repoMainRef, publishFile}, {repoReleaseRef, publishFile}, {repoTagRef, actionsFile},
		{"refs/heads/topic", actionsFile}, {"refs/tags/latest", publishFile}, {"refs/pull/20/merge", actionsFile},
	} {
		repositoryEvent(t, test.ref, test.file)

		if repositoryWorkflow(test.ref) {
			t.Fatalf("%s cannot run for %s", test.file, test.ref)
		}
	}

	repositoryEvent(t, repoReleaseRef, actionsFile)

	if workflowForge().actions {
		t.Fatal("ordinary uci trusted the repository-only evidence provider")
	}
}

func TestRepositoryPushMapping(t *testing.T) {
	t.Setenv("GITHUB_ACTIONS", "true")

	// Restore process variables even when a later assertion fails.
	for _, key := range []string{"CI_REPO", "CI_REPO_DEFAULT_BRANCH", checkBranch, checkCommit, tagEnv,
		commitRef, pipelineEvent, checkPipeline, "CI_PIPELINE_RERUNS"} {
		t.Setenv(key, "stale")
	}

	for _, test := range []struct{ ref, file, allow, deny string }{
		{repoTagRef, publishFile, publishStep, mainStep}, {repoReleaseRef, actionsFile, sealStep, publishStep},
		{repoMainRef, actionsFile, mainStep, sealStep},
		{repoReleaseRef, actionsFile, sealStep, "propose"}, {repoTagRef, publishFile, publishStep, "propose"},
	} {
		repositoryEvent(t, test.ref, test.file)

		if err := RunRepository(t.Context(), []string{test.deny}); !errors.Is(err, errStep) {
			t.Fatalf("%s accepted %s: %v", test.ref, test.deny, err)
		}

		if !allowedStep(test.allow) || os.Getenv(checkCommit) != head ||
			os.Getenv(checkPipeline) != "31415926535" || os.Getenv("CI_PIPELINE_RERUNS") != "2" {
			t.Fatalf("wrong inputs for %s", test.ref)
		}
	}
}

func pullRun() string {
	return strings.NewReplacer("next-release/main", "feature", `"push"`, `"pull_request"`, `"id":31415926535`,
		`"id":31415926535,"pull_requests":[`+strings.Replace(githubClosed, "next-release/main", "feature", 1)+"]").
		Replace(runData)
}

func reuseActionsPR(t *testing.T, steps ...githubExchange) bool {
	t.Helper()

	pull := strings.Replace(githubClosed, "next-release/main", "feature", 1)
	client := githubFixture(t, append([]githubExchange{
		githubGet("/commits/"+merge+"/pulls", "["+pull+"]"),
		githubGet("/pulls/15", pull),
		githubGet("/git/commits/"+head, `{"sha":"`+head+`","tree":{"sha":"`+githubTree+`"}}`),
	}, steps...)...)
	client.actions = true

	return client.checkedPR(t.Context(), merge, githubTree)
}

func pullReady() string {
	return strings.Replace(readyData, "Approved manifest "+statusDigest, "PR #15 on "+later+" tree "+githubTree, 1)
}

func TestActionsPRRequiresTestedTree(t *testing.T) {
	t.Setenv(checkBranch, testBase)

	// GitHub removed the PR association from the workflow run after merging #20.
	run := strings.NewReplacer("next-release/main", "feature", `"push"`, `"pull_request"`,
		`"id":31415926535`, `"id":31415926535,"pull_requests":[]`).Replace(runData)
	runs := workflowRuns(run)
	lint := strings.Replace(readyData, actionsReady, checkLint, 1)
	unit := strings.Replace(readyData, actionsReady, checkUnit, 1)

	if !reuseActionsPR(t, runs, attemptJobs(1, pullReady(), lint, unit)) {
		t.Fatal("lost the verified PR result after merge")
	}

	for _, changed := range []string{
		readyData,
		strings.Replace(pullReady(), "PR #15", "PR #16", 1),
		strings.Replace(pullReady(), later, merge, 1),
		strings.Replace(pullReady(), githubTree, head, 1),
		strings.Replace(pullReady(), `"run_attempt":1`, `"run_attempt":2`, 1),
		strings.Replace(pullReady(), "18:24:59", "18:26:00", 1),
	} {
		if reuseActionsPR(t, runs, attemptJobs(1, changed, lint, unit)) {
			t.Errorf("reused mismatched PR evidence: %s", changed)
		}
	}
}

func TestActionsPRRequiresAllJobs(t *testing.T) {
	t.Setenv(checkBranch, testBase)
	t.Setenv(checkOwner, "")

	runs := workflowRuns(pullRun())
	lint := strings.Replace(readyData, actionsReady, checkLint, 1)
	unit := strings.Replace(readyData, actionsReady, checkUnit, 1)

	if !reuseActionsPR(t, runs, attemptJobs(1, pullReady(), unit, lint)) {
		t.Fatal("could not reuse checks for an identical merged tree")
	}

	for _, jobs := range []githubExchange{
		attemptJobs(1, pullReady(), unit), attemptJobs(1, unit, lint), attemptJobs(1, pullReady(), lint, unit, lint),
		attemptJobs(1, pullReady(), lint, strings.Replace(unit, successState, "skipped", 1)),
		attemptJobs(1, pullReady(), lint, strings.Replace(unit, "18:25:00", "18:26:00", 1)),
	} {
		if reuseActionsPR(t, runs, jobs) {
			t.Fatalf("reused incomplete or ambiguous checks: %s", jobs.response)
		}
	}
}

func TestActionsPRRequiresExactRun(t *testing.T) {
	t.Setenv(checkBranch, testBase)
	t.Setenv(checkOwner, checkBot)

	run := pullRun()
	for _, runs := range []githubExchange{
		workflowRuns(), workflowRuns(run, run), workflowRuns(strings.Replace(run, successState, "failure", 1)),
		workflowRuns(strings.Replace(run, actionsFile, publishFile, 1)), workflowRuns(strings.Replace(run, later, merge, 1)),
		workflowRuns(strings.Replace(run, head, later, 1)), workflowRuns(strings.Replace(run, "pull_request\"", "push\"", 1)),
	} {
		if reuseActionsPR(t, runs) {
			t.Fatalf("reused another PR, base or workflow: %s", runs.response)
		}
	}
}
