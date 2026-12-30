package release

import (
	"context"
	"net/http"
)

// The caller already verified the merged PR, repository and full head tree.
// Missing or ambiguous evidence is a cache miss, never a reason to skip tests.
func (g *GitHub) actionsPR(ctx context.Context, pull githubPull) bool {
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

	for _, job := range []string{checkLint, checkUnit, actionsReady} {
		if !passedBeforeMerge(jobs, run, job, run.Started, pull.MergedAt) {
			return false
		}
	}

	return true
}

func (run *actionsRun) successful() bool {
	return run.Status == actionsCompleted && run.Conclusion == successState &&
		run.ID > 0 && run.Attempt > 0 && !run.Started.IsZero()
}

func (run *actionsRun) forPull(pull githubPull) bool {
	if len(run.Pulls) != 1 || run.Event != "pull_request" || !run.workflowFile() {
		return false
	}

	link := &run.Pulls[0]

	return run.SHA == pull.Head.SHA && run.Branch == pull.Head.Ref && link.Number == pull.Number &&
		link.Head.SHA == run.SHA && link.Base.Ref == actionsBase && commitSHA(pull.Base.SHA) &&
		link.Base.SHA == pull.Base.SHA
}
