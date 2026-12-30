package release

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	actionsRepo      = "RevoTale/ci"
	actionsURL       = "https://github.com/" + actionsRepo + "/actions/runs/"
	actionsFile      = ".github/workflows/ci.yml"
	actionsReady     = "ci/ready"
	actionsCompleted = "completed"
)

func (g *GitHub) statusTarget() (string, bool) {
	if !g.actions {
		target := os.Getenv("CI_PIPELINE_URL") + "/" + os.Getenv("CI_WORKFLOW_NUMBER")

		return target, trustedTarget(target)
	}

	suffix := os.Getenv(actionsRunID) + "/attempts/" + os.Getenv(actionsAttempt)

	return actionsURL + suffix, g.Repo == actionsRepo && g.Base == actionsBase &&
		regexp.MustCompile(`^[1-9][0-9]*/attempts/[1-9][0-9]*$`).MatchString(suffix)
}

// Only this repository publishes its tools through Actions. Consumers keep
// the Woodpecker evidence checks even when they have a workflow named ci.yml.
type actionsRun struct {
	Created    time.Time `json:"created_at"`     //nolint:tagliatelle // GitHub REST field name.
	Started    time.Time `json:"run_started_at"` //nolint:tagliatelle // GitHub REST field name.
	Branch     string    `json:"head_branch"`    //nolint:tagliatelle // GitHub REST field name.
	SHA        string    `json:"head_sha"`       //nolint:tagliatelle // GitHub REST field name.
	Path       string
	Event      string
	Status     string
	Conclusion string
	Pulls      []githubPull `json:"pull_requests"` //nolint:tagliatelle // GitHub REST field name.
	ID         int64
	Number     int64 `json:"run_number"`  //nolint:tagliatelle // GitHub REST field name.
	Attempt    int64 `json:"run_attempt"` //nolint:tagliatelle // GitHub REST field name.
}

type actionsPage struct {
	Runs  []actionsRun `json:"workflow_runs"` //nolint:tagliatelle // GitHub REST field name.
	Total int          `json:"total_count"`   //nolint:tagliatelle // GitHub REST field name.
}

func (run *actionsRun) workflowFile() bool {
	// GitHub can include the ref after the workflow path.
	return run.Path == actionsFile || run.Path == actionsFile+"@"+run.Branch ||
		run.Path == actionsFile+"@refs/heads/"+run.Branch
}

func (run *actionsRun) matches(sha string) bool {
	return run.workflowFile() && run.Event == pushEvent && run.Branch == "next-release/main" && run.SHA == sha &&
		run.ID > 0 && run.Number > 0 && run.Attempt > 0 && !run.Created.IsZero()
}

// GitHub increments run_number per push and run_attempt per rerun. A newer
// pending push must block an older success even before it can post a status.
func (g *GitHub) actionsPush(ctx context.Context, sha string, mergedAt time.Time) (*actionsRun, error) {
	query := url.Values{"head_sha": {sha}, "event": {pushEvent}, "branch": {g.releaseBranch()},
		"per_page": {strconv.Itoa(githubPageSize)}}

	var page actionsPage

	if err := g.Do(ctx, http.MethodGet, "/actions/workflows/ci.yml/runs?"+query.Encode(), nil, &page); err != nil {
		return nil, err
	}

	var latest *actionsRun

	for idx := range page.Runs {
		run := &page.Runs[idx]
		if !run.matches(sha) {
			return nil, errPlan
		}

		if !run.Created.After(mergedAt) && (latest == nil || run.Number > latest.Number) {
			latest = run
		}
	}

	if latest == nil || page.Total != len(page.Runs) {
		return nil, errPlan
	}

	return latest, nil
}

// A post-merge rerun replaces the latest result in the list API. Walk back
// only over attempts started after the merge, never over a failed approval.
func (g *GitHub) actionsAtMerge(ctx context.Context, sha string, mergedAt time.Time) (*actionsRun, error) {
	run, err := g.actionsPush(ctx, sha, mergedAt)
	if err != nil {
		return nil, err
	}

	for run.Started.After(mergedAt) && run.Attempt > 1 {
		var previous actionsRun

		path := fmt.Sprintf("/actions/runs/%d/attempts/%d", run.ID, run.Attempt-1)
		if err := g.Do(ctx, http.MethodGet, path, nil, &previous); err != nil {
			return nil, err
		}

		if !previous.matches(sha) || previous.ID != run.ID || previous.Number != run.Number ||
			previous.Attempt != run.Attempt-1 {
			return nil, errPlan
		}

		run = &previous
	}

	return run, nil
}

func (g *GitHub) actionsStatus(ctx context.Context, items []candidateReport, sha, owner, digest string,
	mergedAt time.Time,
) error {
	if g.Repo != actionsRepo || g.Base != actionsBase || !commitSHA(sha) {
		return errPlan
	}

	// The statuses endpoint returns newest first, including pending and failed attempts.
	for idx := range items {
		seal := &items[idx]
		if !strings.EqualFold(seal.Context, planStatus) || seal.CreatedAt.After(mergedAt) {
			continue
		}

		if !seal.passed(owner) || seal.Description != digest {
			return errPlan
		}

		run, err := g.actionsAtMerge(ctx, sha, mergedAt)
		if err != nil {
			return err
		}

		return g.verifySeal(ctx, run, seal, mergedAt)
	}

	return errPlan
}

type actionsJob struct {
	Completed  time.Time `json:"completed_at"` //nolint:tagliatelle // GitHub REST field name.
	SHA        string    `json:"head_sha"`     //nolint:tagliatelle // GitHub REST field name.
	Name       string
	Status     string
	Conclusion string
	ID         int64
	RunID      int64 `json:"run_id"`      //nolint:tagliatelle // GitHub REST field name.
	Attempt    int64 `json:"run_attempt"` //nolint:tagliatelle // GitHub REST field name.
}

func (g *GitHub) actionsJobs(ctx context.Context, run *actionsRun) ([]actionsJob, error) {
	var page struct {
		Jobs  []actionsJob
		Total int `json:"total_count"` //nolint:tagliatelle // GitHub REST field name.
	}

	path := fmt.Sprintf("/actions/runs/%d/attempts/%d/jobs?per_page=%d", run.ID, run.Attempt, githubPageSize)
	if err := g.Do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return nil, err
	}

	if page.Total != len(page.Jobs) {
		return nil, errPlan
	}

	return page.Jobs, nil
}

func (job *actionsJob) passed(run *actionsRun) bool {
	return job.RunID == run.ID && job.SHA == run.SHA && (job.Attempt == 0 || job.Attempt == run.Attempt) &&
		job.Status == actionsCompleted && job.Conclusion == successState && !job.Completed.Before(run.Started)
}

// The final job can unlock the merge before GitHub updates the workflow itself.
func (g *GitHub) verifySeal(ctx context.Context, run *actionsRun, seal *candidateReport, mergedAt time.Time) error {
	target := fmt.Sprintf("%s%d/attempts/%d", actionsURL, run.ID, run.Attempt)
	if seal.TargetURL != target || run.Status != actionsCompleted || run.Conclusion != successState ||
		run.Started.Before(run.Created) || seal.CreatedAt.Before(run.Started) {
		return errPlan
	}

	jobs, err := g.actionsJobs(ctx, run)
	if err != nil {
		return err
	}

	if !passedBeforeMerge(jobs, run, actionsReady, seal.CreatedAt, mergedAt) {
		return errPlan
	}

	return nil
}

func passedBeforeMerge(jobs []actionsJob, run *actionsRun, name string, earliest, merged time.Time) bool {
	found := false

	for idx := range jobs {
		job := &jobs[idx]
		if job.Name != name {
			continue
		}

		if found || !job.passed(run) || job.Completed.Before(earliest) || job.Completed.After(merged) {
			return false
		}

		found = true
	}

	return found
}
