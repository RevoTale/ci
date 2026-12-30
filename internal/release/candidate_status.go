package release

import (
	"context"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

const (
	nativeCandidateContext = "ci/woodpecker/push/candidate"
	statusOwnerEnv         = "UCI_WOODPECKER_OWNER"
)

type candidateReport struct {
	checkStatus

	CreatedAt   time.Time `json:"created_at"` //nolint:tagliatelle // GitHub REST field name.
	Description string
}

func (g *GitHub) candidateStatus(ctx context.Context, sha, owner, expected string, mergedAt time.Time) error {
	if mergedAt.IsZero() || !validDigest(expected) {
		return errPlan
	}

	items, err := githubList[candidateReport](ctx, g, "/commits/"+sha+"/statuses")
	if err != nil {
		return err
	}

	if g.actions {
		return g.actionsStatus(ctx, items, sha, owner, expected, mergedAt)
	}

	latest, err := latestCandidateReports(items, mergedAt)
	if err != nil {
		return err
	}

	return latest.verify(owner, expected)
}

func (reports candidateReports) verify(owner, expected string) error {
	seal, workflow := reports[planStatus], reports[nativeCandidateContext]
	if !seal.passed(owner) || !workflow.passed(os.Getenv(statusOwnerEnv)) ||
		seal.TargetURL != workflow.TargetURL || seal.Description != expected {
		return errPlan
	}

	return nil
}

func (report candidateReport) passed(owner string) bool {
	return owner != "" && strings.EqualFold(report.Creator.Login, owner) && report.State == successState
}

func (report candidateReport) inScope(mergedAt time.Time) bool {
	return (strings.EqualFold(report.Context, planStatus) || strings.EqualFold(report.Context, nativeCandidateContext)) &&
		!report.CreatedAt.After(mergedAt)
}

type candidateReports map[string]candidateReport

// Once a new attempt begins, never use a success from before it.
func (reports candidateReports) observe(item candidateReport) {
	key := strings.ToLower(item.Context)
	if len(reports) < 2 && (reports[key].Context == "" || item.State != successState) {
		reports[key] = item
	}
}

// GitHub lists statuses newest first, but an older pipeline may finish late.
// Freeze evidence at merge. Later restarts cannot approve or invalidate a release.
func latestCandidateReports(items []candidateReport, mergedAt time.Time) (candidateReports, error) {
	latest := make(candidateReports)

	var pipeline int

	for _, item := range items {
		if !item.inScope(mergedAt) {
			continue
		}

		number, err := strconv.Atoi(path.Base(path.Dir(item.TargetURL)))
		if err != nil || !trustedTarget(item.TargetURL) || item.CreatedAt.IsZero() {
			return nil, errPlan
		}

		if number > pipeline {
			clear(latest)

			pipeline = number
		}

		if number == pipeline {
			latest.observe(item)
		}
	}

	return latest, nil
}
