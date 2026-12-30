package release

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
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

	if len(args) == 1 && args[0] == "propose" {
		forge.proposal = os.Stdout
		args = []string{mainStep}
	}

	return runProtected(ctx, args, forge)
}

func (g *GitHub) repositoryPush() bool {
	positive := regexp.MustCompile(`^[1-9][0-9]*$`)

	return g.Repo == actionsRepo && g.Base == actionsBase &&
		positive.MatchString(os.Getenv(actionsRunID)) && positive.MatchString(os.Getenv(actionsAttempt)) &&
		os.Getenv("GITHUB_ACTIONS") == "true" && trustedEvent(os.Getenv(eventRef)) &&
		os.Getenv("GITHUB_REPOSITORY") == g.Repo && os.Getenv("GITHUB_REF_PROTECTED") == "true" &&
		commitSHA(os.Getenv(actionsSHA)) && repositoryWorkflow(os.Getenv(eventRef))
}

// A missing tag push can be recovered by dispatching on that existing tag.
// Publication still checks the live ref, merge and original approval.
func trustedEvent(ref string) bool {
	event := os.Getenv("GITHUB_EVENT_NAME")

	return event == pushEvent || (event == "workflow_dispatch" && strings.HasPrefix(ref, "refs/tags/"))
}

func writeApproval(output io.Writer, hash string) error {
	if !validDigest(hash) {
		return errPlan
	}

	if _, err := fmt.Fprintf(output, "digest=%s\nattempt=%s\n", hash, os.Getenv(actionsAttempt)); err != nil {
		return fmt.Errorf("record candidate digest: %w", err)
	}

	return nil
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
