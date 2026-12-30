package release

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const (
	runData = `{"id":31415926535,"run_number":42,"run_attempt":1,"event":"push","path":".github/workflows/ci.yml",` +
		`"head_sha":"` + head + `","head_branch":"next-release/main","status":"completed","conclusion":"success",` +
		`"created_at":"2026-11-28T18:20:00Z","run_started_at":"2026-11-28T18:21:00Z","updated_at":"2026-11-28T18:26:00Z"}`
	approvedStep = `{"name":"Approved manifest ` + statusDigest + `","status":"completed","conclusion":"success",` +
		`"completed_at":"2026-11-28T18:24:59Z"}`
	readyData = `{"id":42,"run_id":31415926535,"run_attempt":1,"head_sha":"` + head + `","name":"ci/ready",` +
		`"status":"completed","conclusion":"success","completed_at":"2026-11-28T18:25:00Z","steps":[` + approvedStep + `]}`
)

func workflowRuns(runs ...string) githubExchange {
	return githubGet("/actions/workflows/ci.yml/runs",
		fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, len(runs), strings.Join(runs, ",")))
}

func attemptJobs(attempt int, jobs ...string) githubExchange {
	return githubGet(fmt.Sprintf("/actions/runs/31415926535/attempts/%d/jobs", attempt),
		fmt.Sprintf(`{"total_count":%d,"jobs":[%s]}`, len(jobs), strings.Join(jobs, ",")))
}

func verifyActions(t *testing.T, requests ...githubExchange) error {
	t.Helper()

	client := githubFixture(t, requests...)
	client.actions = true

	return client.candidateStatus(t.Context(), head, "", statusDigest, mergeTime())
}

func TestActionsOutput(t *testing.T) {
	t.Setenv(actionsAttempt, "2")

	var output strings.Builder

	if err := writeApproval(&output, statusDigest+"\nattempt=3"); !errors.Is(err, errPlan) {
		t.Fatal("accepted invalid digest")
	}

	if err := writeApproval(&output, statusDigest); err != nil {
		t.Fatal(err)
	}

	if output.String() != "digest="+statusDigest+"\nattempt=2\n" {
		t.Fatalf("approval outputs: %s", output.String())
	}
}

func TestActionsRequiresExactManifest(t *testing.T) {
	t.Parallel()

	for _, step := range []string{
		"", approvedStep + "," + approvedStep,
		strings.Replace(approvedStep, githubHash, strings.Repeat("c", 64), 1),
		strings.Replace(approvedStep, "Approved manifest ", "Unrelated ", 1),
		strings.Replace(approvedStep, "completed", "in_progress", 1),
		strings.Replace(approvedStep, "success", "skipped", 1),
		strings.Replace(approvedStep, "18:24:59", "18:25:01", 1),
		strings.Replace(approvedStep, "18:24:59", "18:20:59", 1),
	} {
		ready := strings.Replace(readyData, approvedStep, step, 1)
		if err := verifyActions(t, workflowRuns(runData), attemptJobs(1, ready)); !errors.Is(err, errPlan) {
			t.Fatalf("accepted invalid approval step %s: %v", step, err)
		}
	}
}

func TestActionsRequiresExactPush(t *testing.T) {
	t.Parallel()

	for from, replacement := range map[string]string{
		"push":              "pull_request",
		"ci.yml":            "another.yml",
		"next-release/main": "main",
		head:                later,
		"completed":         "in_progress",
		"success":           "failure",
		"31415926535":       "0",
		`"run_attempt":1`:   `"run_attempt":0`,
		"18:21:00":          "18:19:30",
	} {
		run := strings.Replace(runData, from, replacement, 1)
		if err := verifyActions(t, workflowRuns(run)); !errors.Is(err, errPlan) {
			t.Fatalf("accepted %q changed to %q: %v", from, replacement, err)
		}
	}
}

func TestActionsRequiresCompletedReadyJobAtMerge(t *testing.T) {
	t.Parallel()

	runs := workflowRuns(runData)

	for _, jobs := range []githubExchange{
		attemptJobs(1), attemptJobs(1, readyData, readyData),
		attemptJobs(1, strings.Replace(readyData, actionsReady, "another", 1)),
		attemptJobs(1, strings.Replace(readyData, "18:25:00", "18:23:00", 1)),
		attemptJobs(1, strings.Replace(readyData, "18:25:00", "18:26:00", 1)),
		attemptJobs(1, strings.Replace(readyData, head, later, 1)),
		attemptJobs(1, strings.Replace(readyData, "31415926535", "31415926536", 1)),
		attemptJobs(1, strings.Replace(readyData, `"run_attempt":1`, `"run_attempt":2`, 1)),
		attemptJobs(1, strings.Replace(readyData, actionsCompleted, "in_progress", 1)),
		attemptJobs(1, strings.Replace(readyData, successState, "skipped", 1)),
	} {
		if err := verifyActions(t, runs, jobs); !errors.Is(err, errPlan) {
			t.Fatalf("accepted invalid ci/ready evidence %s: %v", jobs.response, err)
		}
	}
}

func TestActionsNewerPushBlocksStaleSeal(t *testing.T) {
	t.Parallel()

	newer := strings.NewReplacer("31415926535", "31415926536", ":42,", ":43,", "completed", "queued").Replace(runData)

	if err := verifyActions(t, workflowRuns(newer, runData)); !errors.Is(err, errPlan) {
		t.Fatalf("accepted earlier green push while the new push was queued: %v", err)
	}

	after := strings.Replace(newer, "18:20:00", "18:26:00", 1)
	if err := verifyActions(t, workflowRuns(runData, after), attemptJobs(1, readyData)); err != nil {
		t.Fatalf("a post-merge push changed the result: %v", err)
	}
}

func TestActionsRetryAfterMerge(t *testing.T) {
	t.Parallel()

	second := strings.Replace(runData, `"run_attempt":1`, `"run_attempt":2`, 1)
	after := strings.Replace(second, "18:21:00", "18:26:00", 1)
	first := githubGet("/actions/runs/31415926535/attempts/1", runData)

	if err := verifyActions(t, workflowRuns(after), first, attemptJobs(1, readyData)); err != nil {
		t.Fatalf("post-merge attempt blocked publication retry: %v", err)
	}

	first.response = strings.Replace(runData, "success", "failure", 1)
	if err := verifyActions(t, workflowRuns(after), first); !errors.Is(err, errPlan) {
		t.Fatalf("post-merge attempt retroactively approved a failed release: %v", err)
	}

	retry := strings.Replace(readyData, `"run_attempt":1`, `"run_attempt":2`, 1)
	if err := verifyActions(t, workflowRuns(second), attemptJobs(2, retry)); err != nil {
		t.Fatalf("rejected a successful retry before merge: %v", err)
	}
}
