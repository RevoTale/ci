package release

import (
	"context"
	"fmt"
	"net/http"
)

// The caller already verified the merged PR, repository and full head tree.
// Missing or ambiguous evidence is a cache miss, never a reason to skip tests.
func (g *GitHub) actionsPR(ctx context.Context, pull githubPull, tree string) bool {
	var page actionsPage

	path := "/actions/workflows/ci.yml/runs?event=pull_request&head_sha=" + pull.Head.SHA
	if err := g.Do(ctx, http.MethodGet, path, nil, &page); err != nil || page.Total != 1 || len(page.Runs) != 1 {
		return false
	}

	run := &page.Runs[0]
	if !run.forPull(pull) || !run.successful() {
		return false
	}

	jobs, err := g.actionsJobs(ctx, run)
	if err != nil {
		return false
	}

	for _, job := range []string{checkLint, checkUnit} {
		if passedBeforeMerge(jobs, run, job, pull.MergedAt) == nil {
			return false
		}
	}

	ready := passedBeforeMerge(jobs, run, actionsReady, pull.MergedAt)
	result := fmt.Sprintf("%d on %s tree %s", pull.Number, pull.Base.SHA, tree)

	return ready != nil && ready.passedStep(run, "PR #", result)
}

func (run *actionsRun) successful() bool {
	return run.Status == actionsCompleted && run.Conclusion == successState &&
		run.ID > 0 && run.Attempt > 0 && !run.Started.IsZero()
}

func (run *actionsRun) forPull(pull githubPull) bool {
	return run.Event == "pull_request" && run.workflowFile() && run.SHA == pull.Head.SHA &&
		run.Branch == pull.Head.Ref && commitSHA(pull.Base.SHA) && run.consistentLink(pull)
}

// GitHub may clear pull_requests after merge. Always require the tested tree
// in ci/ready and reject a conflicting association when one is present.
func (run *actionsRun) consistentLink(pull githubPull) bool {
	if len(run.Pulls) == 0 {
		return true
	}

	link := &run.Pulls[0]

	return len(run.Pulls) == 1 && link.Number == pull.Number && link.Head.SHA == run.SHA &&
		link.Base.Ref == actionsBase && link.Base.SHA == pull.Base.SHA
}
