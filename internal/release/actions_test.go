package release

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const (
	runTarget = "https://github.com/RevoTale/ci/actions/runs/31415926535/attempts/1"
	runData   = `{"id":31415926535,"run_number":42,"run_attempt":1,"event":"push","path":".github/workflows/ci.yml",` +
		`"head_sha":"` + head + `","head_branch":"next-release/main","status":"completed","conclusion":"success",` +
		`"created_at":"2026-11-28T18:20:00Z","run_started_at":"2026-11-28T18:21:00Z","updated_at":"2026-11-28T18:26:00Z"}`
	afterMerge = "2026-11-28T18:26:00Z"
	readyData  = `{"id":42,"run_id":31415926535,"head_sha":"` + head + `","name":"ci/ready",` +
		`"status":"completed","conclusion":"success","completed_at":"2026-11-28T18:25:00Z"}`
)

func workflowRuns(runs ...string) githubExchange {
	return githubGet("/actions/workflows/ci.yml/runs",
		fmt.Sprintf(`{"total_count":%d,"workflow_runs":[%s]}`, len(runs), strings.Join(runs, ",")))
}

func attemptJobs(attempt int, jobs ...string) githubExchange {
	return githubGet(fmt.Sprintf("/actions/runs/31415926535/attempts/%d/jobs", attempt),
		fmt.Sprintf(`{"total_count":%d,"jobs":[%s]}`, len(jobs), strings.Join(jobs, ",")))
}

func verifyActions(t *testing.T, reports string, requests ...githubExchange) error {
	t.Helper()

	statuses := githubGet("/commits/"+head+"/statuses", "["+reports+"]")
	client := githubFixture(t, append([]githubExchange{statuses}, requests...)...)
	client.actions = true

	return client.candidateStatus(t.Context(), head, statusPublisher, statusDigest, mergeTime())
}

func TestActionsReport(t *testing.T) {
	t.Setenv("GITHUB_RUN_ID", "31415926535")
	t.Setenv("GITHUB_RUN_ATTEMPT", "1")

	client := githubFixture(t, githubExchange{http.MethodPost, "/statuses/" + head, "{}"})
	client.actions = true
	cycle := Cycle{Commit: head, Forge: client}

	if err := cycle.report(t.Context(), successState, statusDigest); err != nil {
		t.Fatal(err)
	}

	mock, ok := client.transport.(*githubTransport)
	if !ok || !strings.Contains(mock.status, `"target_url":"`+runTarget+`"`) {
		t.Fatal("candidate report did not link the exact Actions attempt")
	}

	for _, invalid := range []string{"", "0", "01", "1/2", "1?x=1"} {
		t.Setenv("GITHUB_RUN_ATTEMPT", invalid)

		if err := cycle.report(t.Context(), pendingStep, "pending"); !errors.Is(err, errPlan) {
			t.Fatalf("accepted invalid attempt %q: %v", invalid, err)
		}
	}
}

func TestActionsRequiresLatestSeal(t *testing.T) {
	t.Parallel()

	seal := candidateReportJSON(planStatus, statusPublisher, runTarget, successState)
	for _, reports := range []string{
		"",
		strings.Replace(seal, statusPublisher, "other", 1),
		strings.Replace(seal, githubHash, strings.Repeat("a", 64), 1),
		strings.Replace(seal, reportTime, afterMerge, 1),
		candidateReportJSON(planStatus, statusPublisher, runTarget, pendingStep) + "," + seal,
		candidateReportJSON(planStatus, statusPublisher, runTarget, failureStep) + "," + seal,
	} {
		if err := verifyActions(t, reports); !errors.Is(err, errPlan) {
			t.Fatalf("accepted invalid candidate evidence %s: %v", reports, err)
		}
	}

	for _, suffix := range []string{"?x=1", "/2", "#anchor", "/../1"} {
		report := candidateReportJSON(planStatus, statusPublisher, runTarget+suffix, successState)
		if err := verifyActions(t, report, workflowRuns(runData)); !errors.Is(err, errPlan) {
			t.Fatalf("accepted noncanonical attempt URL suffix %q: %v", suffix, err)
		}
	}
}

func TestActionsRequiresExactPush(t *testing.T) {
	t.Parallel()

	seal := candidateReportJSON(planStatus, statusPublisher, runTarget, successState)

	for from, replacement := range map[string]string{
		"push":              "pull_request",
		"ci.yml":            "another.yml",
		"next-release/main": "main",
		head:                later,
		"completed":         "in_progress",
		"success":           "failure",
		"31415926535":       "31415926536",
		`"run_attempt":1`:   `"run_attempt":2`,
		"18:21:00":          "18:24:30",
	} {
		run := strings.Replace(runData, from, replacement, 1)
		if err := verifyActions(t, seal, workflowRuns(run)); !errors.Is(err, errPlan) {
			t.Fatalf("accepted %q changed to %q: %v", from, replacement, err)
		}
	}
}

func TestActionsRequiresCompletedReadyJobAtMerge(t *testing.T) {
	t.Parallel()

	seal := candidateReportJSON(planStatus, statusPublisher, runTarget, successState)
	runs := workflowRuns(runData)

	for _, jobs := range []githubExchange{
		attemptJobs(1), attemptJobs(1, readyData, readyData),
		attemptJobs(1, strings.Replace(readyData, actionsReady, "another", 1)),
		attemptJobs(1, strings.Replace(readyData, "18:25:00", "18:23:00", 1)),
		attemptJobs(1, strings.Replace(readyData, "18:25:00", "18:26:00", 1)),
		attemptJobs(1, strings.Replace(readyData, head, later, 1)),
		attemptJobs(1, strings.Replace(readyData, "31415926535", "31415926536", 1)),
		attemptJobs(1, strings.Replace(readyData, "{", `{"run_attempt":2,`, 1)),
		attemptJobs(1, strings.Replace(readyData, actionsCompleted, "in_progress", 1)),
		attemptJobs(1, strings.Replace(readyData, successState, "skipped", 1)),
	} {
		if err := verifyActions(t, seal, runs, jobs); !errors.Is(err, errPlan) {
			t.Fatalf("accepted invalid ci/ready evidence %s: %v", jobs.response, err)
		}
	}
}

func TestActionsNewerPushBlocksStaleSeal(t *testing.T) {
	t.Parallel()

	seal := candidateReportJSON(planStatus, statusPublisher, runTarget, successState)
	newer := strings.NewReplacer("31415926535", "31415926536", ":42,", ":43,", "completed", "queued").Replace(runData)

	if err := verifyActions(t, seal, workflowRuns(newer, runData)); !errors.Is(err, errPlan) {
		t.Fatalf("accepted earlier green push while the new push was queued: %v", err)
	}

	after := strings.Replace(newer, "18:20:00", "18:26:00", 1)
	if err := verifyActions(t, seal, workflowRuns(runData, after), attemptJobs(1, readyData)); err != nil {
		t.Fatalf("a post-merge push changed the result: %v", err)
	}
}

func TestActionsRetryAfterMerge(t *testing.T) {
	t.Parallel()

	seal := candidateReportJSON(planStatus, statusPublisher, runTarget, successState)
	second := strings.Replace(runData, `"run_attempt":1`, `"run_attempt":2`, 1)
	after := strings.Replace(second, "18:21:00", "18:26:00", 1)
	pending := strings.Replace(seal, reportTime, afterMerge, 1)
	pending = strings.Replace(pending, successState, pendingStep, 1)
	first := githubGet("/actions/runs/31415926535/attempts/1", runData)

	if err := verifyActions(t, pending+","+seal, workflowRuns(after), first, attemptJobs(1, readyData)); err != nil {
		t.Fatalf("post-merge attempt blocked publication retry: %v", err)
	}

	first.response = strings.Replace(runData, "success", "failure", 1)
	if err := verifyActions(t, seal, workflowRuns(after), first); !errors.Is(err, errPlan) {
		t.Fatalf("post-merge attempt retroactively approved a failed release: %v", err)
	}

	retry := strings.Replace(seal, "/attempts/1", "/attempts/2", 1)
	if err := verifyActions(t, retry+","+seal, workflowRuns(second), attemptJobs(2, readyData)); err != nil {
		t.Fatalf("rejected a successful retry before merge: %v", err)
	}
}
