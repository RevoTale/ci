package release

import (
	"context"
	"os"
	"path"
	"strconv"
	"strings"
)

const (
	nativeCandidateContext = "ci/woodpecker/push/candidate"
	statusOwnerEnv         = "UCI_WOODPECKER_OWNER"
)

type candidateReport struct {
	checkStatus

	Description string
}

func (g *GitHub) candidateStatus(ctx context.Context, sha, owner, expected string) error {
	items, err := githubList[candidateReport](ctx, g, "/commits/"+sha+"/statuses")
	if err != nil {
		return err
	}

	latest, err := latestCandidateReports(items)
	if err != nil {
		return err
	}

	seal, workflow := latest[planStatus], latest[nativeCandidateContext]
	if !seal.passed(owner) || !workflow.passed(os.Getenv(statusOwnerEnv)) ||
		seal.TargetURL != workflow.TargetURL || !validDigest(seal.Description) ||
		(expected != "" && seal.Description != expected) {
		return errPlan
	}

	return nil
}

func (report candidateReport) passed(owner string) bool {
	return owner != "" && strings.EqualFold(report.Creator.Login, owner) && report.State == successState
}

// GitHub lists statuses newest first, but an older pipeline may finish late.
// Keep the first report per context from the highest pipeline number only.
func latestCandidateReports(items []candidateReport) (map[string]candidateReport, error) {
	latest := make(map[string]candidateReport)

	var pipeline int

	for _, item := range items {
		key := strings.ToLower(item.Context)
		if key != planStatus && key != nativeCandidateContext {
			continue
		}

		number, err := strconv.Atoi(path.Base(path.Dir(item.TargetURL)))
		if err != nil || !trustedTarget(item.TargetURL) {
			return nil, errPlan
		}

		if number > pipeline {
			clear(latest)
			pipeline = number
		}

		if number == pipeline && latest[key].Context == "" {
			latest[key] = item
		}
	}

	return latest, nil
}
