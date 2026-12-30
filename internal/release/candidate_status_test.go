package release

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	statusPublisher = "release-bot"
	statusDigest    = "sha256:" + githubHash
	statusPipeline  = checkOrigin + "/repos/4/pipeline/100"
	statusWorkflow  = statusPipeline + "/1"
	reportPending   = "pending"
	reportTime      = "2026-11-28T18:24:00Z"
)

func mergeTime() time.Time {
	return time.Date(2026, time.November, 28, 18, 25, 28, 0, time.UTC)
}

func candidateReportJSON(name, creator, target, state string) string {
	return `{"created_at":"` + reportTime + `","context":"` + name +
		`","creator":{"login":"` + creator + `"},"target_url":"` + target +
		`","state":"` + state + `","description":"` + statusDigest + `"}`
}

func verifyCandidateReports(t *testing.T, expected string, reports ...string) error {
	t.Helper()

	client := githubFixture(t, githubGet("/commits/"+head+"/statuses", "["+strings.Join(reports, ",")+"]"))

	return client.candidateStatus(t.Context(), head, statusPublisher, expected, mergeTime())
}

func TestCandidateRequiresMergeTimeAndDigest(t *testing.T) {
	t.Parallel()

	client := githubFixture(t)
	if err := client.candidateStatus(t.Context(), head, statusPublisher, "", mergeTime()); !errors.Is(err, errPlan) {
		t.Fatalf("accepted a missing manifest digest: %v", err)
	}

	err := client.candidateStatus(t.Context(), head, statusPublisher, statusDigest, time.Time{})
	if !errors.Is(err, errPlan) {
		t.Fatalf("accepted a missing merge time: %v", err)
	}
}

func TestCandidateEvidenceAtMerge(t *testing.T) {
	t.Setenv(statusOwnerEnv, checkBot)
	prepareCheckWorkspace(t)

	workflow := candidateReportJSON(nativeCandidateContext, checkBot, checkURL, successState)
	seal := candidateReportJSON(planStatus, statusPublisher, checkURL, successState)
	next := candidateReportJSON(nativeCandidateContext, checkBot, statusWorkflow, "error")
	laterReport := strings.Replace(next, reportTime, "2026-11-28T18:26:00Z", 1)

	if err := verifyCandidateReports(t, statusDigest, laterReport, workflow, seal); err != nil {
		t.Fatalf("post-merge restart blocked recovery: %v", err)
	}

	if err := verifyCandidateReports(t, statusDigest, next, workflow, seal); !errors.Is(err, errPlan) {
		t.Fatalf("ignored pre-merge failure: %v", err)
	}

	lateSeal := strings.Replace(seal, reportTime, "2026-11-28T18:26:00Z", 1)
	if err := verifyCandidateReports(t, statusDigest, workflow, lateSeal); !errors.Is(err, errPlan) {
		t.Fatalf("accepted approval created after merge: %v", err)
	}
}

func TestCandidateAttemptLinks(t *testing.T) {
	t.Setenv("CI_WORKFLOW_NUMBER", "3")
	statusEnvironment(t)

	for _, state := range []string{pendingStep, failureStep, successState} {
		client := githubFixture(t, githubExchange{http.MethodPost, "/statuses/" + head, "{}"})
		cycle := Cycle{Commit: head, Forge: client}

		if err := cycle.report(t.Context(), state, statusDigest); err != nil {
			t.Fatal(err)
		}

		mock, ok := client.transport.(*githubTransport)
		if !ok || !strings.Contains(mock.status, `"state":"`+state+`"`) ||
			!strings.Contains(mock.status, `"context":"uci/candidate"`) ||
			!strings.Contains(mock.status, `"target_url":"`+checkURL+`"`) {
			t.Fatalf("missing candidate status or workflow link for %s", state)
		}
	}
}

func TestCandidateStatusAfterRestart(t *testing.T) {
	t.Setenv(statusOwnerEnv, checkBot)
	prepareCheckWorkspace(t)

	workflow := candidateReportJSON(nativeCandidateContext, checkBot, statusWorkflow, successState)
	seal := candidateReportJSON(planStatus, statusPublisher, statusWorkflow, successState)
	start := candidateReportJSON(planStatus, statusPublisher, statusPipeline+"/2", reportPending)
	older := candidateReportJSON(nativeCandidateContext, checkBot, checkURL, "error")

	if err := verifyCandidateReports(t, statusDigest, older, workflow, seal, start); err != nil {
		t.Fatalf("rejected successful retry: %v", err)
	}

	other := "sha256:" + strings.Replace(githubHash, "b", "c", 1)
	if err := verifyCandidateReports(t, other, workflow, seal); !errors.Is(err, errPlan) {
		t.Fatalf("accepted a different manifest: %v", err)
	}

	t.Setenv(statusOwnerEnv, "")

	if err := verifyCandidateReports(t, statusDigest, workflow, seal); !errors.Is(err, errPlan) {
		t.Fatalf("accepted a workflow without a trusted owner: %v", err)
	}
}

func TestCandidateStatusDoesNotFallBack(t *testing.T) {
	t.Setenv(statusOwnerEnv, checkBot)
	prepareCheckWorkspace(t)

	previous := candidateReportJSON(nativeCandidateContext, checkBot, checkURL, successState)
	sealed := candidateReportJSON(planStatus, statusPublisher, checkURL, successState)
	pending := candidateReportJSON(nativeCandidateContext, checkBot, statusWorkflow, reportPending)
	current := candidateReportJSON(planStatus, statusPublisher, statusWorkflow, successState)

	for _, reports := range [][]string{
		{previous, candidateReportJSON(nativeCandidateContext, checkBot, checkURL, reportPending), sealed},
		{pending, previous, sealed},
		{previous, sealed, pending},
		{current, pending, previous, sealed},
		{candidateReportJSON(planStatus, statusPublisher, statusPipeline+"/2", reportPending), previous, sealed},
		{candidateReportJSON(nativeCandidateContext, checkBot, statusWorkflow, "error"), current, previous, sealed},
		{candidateReportJSON(nativeCandidateContext, checkBot, checkURL, "failure"), previous, sealed},
		{candidateReportJSON(planStatus, statusPublisher, checkURL, reportPending), previous, sealed},
	} {
		if err := verifyCandidateReports(t, statusDigest, reports...); !errors.Is(err, errPlan) {
			t.Errorf("accepted stale status %v: %v", reports, err)
		}
	}
}

func TestCandidateStatusRequiresMatchingEvidence(t *testing.T) {
	t.Setenv(statusOwnerEnv, checkBot)
	prepareCheckWorkspace(t)

	workflow := candidateReportJSON(nativeCandidateContext, checkBot, statusWorkflow, successState)
	seal := candidateReportJSON(planStatus, statusPublisher, statusWorkflow, successState)
	foreign := checkOrigin + "/repos/5/pipeline/100/1"

	for _, reports := range [][]string{
		{workflow},
		{seal},
		{workflow, strings.Replace(seal, statusDigest, "invalid", 1)},
		{workflow, strings.Replace(seal, statusPublisher, checkBot, 1)},
		{strings.Replace(workflow, checkBot, statusPublisher, 1), seal},
		{workflow, strings.Replace(seal, statusWorkflow, statusPipeline+"/2", 1)},
		{strings.Replace(workflow, statusWorkflow, foreign, 1), strings.Replace(seal, statusWorkflow, foreign, 1)},
	} {
		if err := verifyCandidateReports(t, statusDigest, reports...); !errors.Is(err, errPlan) {
			t.Errorf("accepted inconsistent status %v: %v", reports, err)
		}
	}
}
