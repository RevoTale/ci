package release

import (
	"errors"
	"strings"
	"testing"
)

const (
	statusPublisher = "release-bot"
	statusDigest    = "sha256:" + githubHash
	statusPipeline  = checkOrigin + "/repos/4/pipeline/100"
	statusWorkflow  = statusPipeline + "/1"
	reportPending   = "pending"
)

func candidateReportJSON(name, creator, target, state string) string {
	return `{"context":"` + name + `","creator":{"login":"` + creator + `"},"target_url":"` + target +
		`","state":"` + state + `","description":"` + statusDigest + `"}`
}

func verifyCandidateReports(t *testing.T, expected string, reports ...string) error {
	t.Helper()

	client := githubFixture(t, githubGet("/commits/"+head+"/statuses", "["+strings.Join(reports, ",")+"]"))

	return client.candidateStatus(t.Context(), head, statusPublisher, expected)
}

func TestCandidateStatusAfterRestart(t *testing.T) {
	t.Setenv(statusOwnerEnv, checkBot)
	prepareCheckWorkspace(t)

	workflow := candidateReportJSON(nativeCandidateContext, checkBot, statusWorkflow, successState)
	seal := candidateReportJSON(planStatus, statusPublisher, statusWorkflow, successState)
	start := candidateReportJSON(planStatus, statusPublisher, statusPipeline+"/2", reportPending)
	older := candidateReportJSON(nativeCandidateContext, checkBot, checkURL, "error")

	for _, expected := range []string{"", statusDigest} {
		if err := verifyCandidateReports(t, expected, older, workflow, seal, start); err != nil {
			t.Fatalf("rejected successful retry: %v", err)
		}
	}

	other := "sha256:" + strings.Replace(githubHash, "b", "c", 1)
	if err := verifyCandidateReports(t, other, workflow, seal); !errors.Is(err, errPlan) {
		t.Fatalf("accepted a different manifest: %v", err)
	}

	t.Setenv(statusOwnerEnv, "")

	if err := verifyCandidateReports(t, "", workflow, seal); !errors.Is(err, errPlan) {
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
		{pending, previous, sealed},
		{previous, sealed, pending},
		{current, pending, previous, sealed},
		{candidateReportJSON(planStatus, statusPublisher, statusPipeline+"/2", reportPending), previous, sealed},
		{candidateReportJSON(nativeCandidateContext, checkBot, statusWorkflow, "error"), current, previous, sealed},
		{candidateReportJSON(nativeCandidateContext, checkBot, checkURL, "failure"), previous, sealed},
		{candidateReportJSON(planStatus, statusPublisher, checkURL, reportPending), previous, sealed},
	} {
		if err := verifyCandidateReports(t, "", reports...); !errors.Is(err, errPlan) {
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
		if err := verifyCandidateReports(t, "", reports...); !errors.Is(err, errPlan) {
			t.Errorf("accepted inconsistent status %v: %v", reports, err)
		}
	}
}
