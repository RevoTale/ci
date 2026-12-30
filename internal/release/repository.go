package release

import (
	"context"
	"fmt"
	"os"
	"strings"
)

const (
	actionsBase    = "main"
	publishFile    = ".github/workflows/publish.yml"
	eventRef       = "GITHUB_REF"
	actionsSHA     = "GITHUB_SHA"
	actionsRunID   = "GITHUB_RUN_ID"
	actionsAttempt = "GITHUB_RUN_ATTEMPT"
)

// RunRepository is the separate entry point for RevoTale/ci. Setting Actions
// variables in a consumer's workflow cannot switch the proof accepted by uci.
func RunRepository(ctx context.Context, args []string) error {
	forge := &GitHub{Repo: actionsRepo, Base: actionsBase, Token: os.Getenv("UCI_TOKEN"), actions: true}
	if len(args) == 0 || !forge.repositoryPush() {
		return errStep
	}

	if err := configurePush(); err != nil {
		return err
	}

	if len(args) == twoArgs && args[0] == "check" && allowedStep(planStep) {
		return RunCheck(ctx, args[1])
	}

	return runProtected(ctx, args, forge)
}

func (g *GitHub) repositoryPush() bool {
	_, validAttempt := g.statusTarget()

	return validAttempt && os.Getenv("GITHUB_ACTIONS") == "true" && os.Getenv("GITHUB_EVENT_NAME") == pushEvent &&
		os.Getenv("GITHUB_REPOSITORY") == g.Repo && os.Getenv("GITHUB_REF_PROTECTED") == "true" &&
		commitSHA(os.Getenv(actionsSHA)) && repositoryWorkflow(os.Getenv(eventRef))
}

func repositoryWorkflow(ref string) bool {
	file := actionsFile
	if tag, ok := strings.CutPrefix(ref, "refs/tags/"); ok && ValidTag(tag) {
		file = publishFile
	} else if ref != "refs/heads/main" && ref != "refs/heads/next-release/main" {
		return false
	}

	return os.Getenv("GITHUB_WORKFLOW_REF") == actionsRepo+"/"+file+"@"+ref
}

// Only the process-local inputs used by the shared release operations are translated.
func configurePush() error {
	ref, event := os.Getenv(eventRef), pushEvent
	branch, _ := strings.CutPrefix(ref, "refs/heads/")

	tag, tagged := strings.CutPrefix(ref, "refs/tags/")
	if tagged {
		event, branch = tagEvent, ""
	} else {
		tag = ""
	}

	for key, value := range map[string]string{
		"CI_REPO": actionsRepo, "CI_REPO_DEFAULT_BRANCH": actionsBase, pipelineEvent: event,
		checkCommit: os.Getenv(actionsSHA), commitRef: ref, checkBranch: branch, tagEnv: tag,
		checkPipeline: os.Getenv(actionsRunID), "CI_PIPELINE_RERUNS": os.Getenv(actionsAttempt),
	} {
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("set %s: %w", key, err)
		}
	}

	return nil
}
