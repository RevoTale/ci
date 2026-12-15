package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

const (
	twoArgs       = 2
	snapshotStep  = "snapshot"
	planStep      = "plan"
	recordStep    = "record"
	mainStep      = "main"
	preflightStep = "preflight"
	stageStep     = "stage"
	sealStep      = "seal"
	publishStep   = "publish"
	versionStep   = "version"
	tagEnv        = "CI_COMMIT_TAG"
	storeEnv      = "UCI_STORE"
	publicEnv     = "UCI_PUBLIC"
)

var errStep = errors.New("operation not permitted for this event or checkout")

type settings struct {
	Environment string   `json:"environment"`
	Images      []string `json:"images"`
	Files       []string `json:"files"`
}

// Run executes exactly one operation. Secrets are supplied only to protected steps.
func Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errStep
	}

	step := args[0]
	if step == "help" {
		log.Print("uci check {lint|unit} | authorize | plan | record | version | " +
			"preflight IMAGE | stage IMAGE | snapshot | seal | main | publish")

		return nil
	}

	if len(args) == twoArgs && step == "check" {
		return RunCheck(ctx, args[1])
	}

	if step == "authorize" && len(args) == 1 {
		return authorizePR(ctx)
	}

	return runProtected(ctx, args)
}

func runProtected(ctx context.Context, args []string) error {
	step := args[0]
	if !allowedStep(step) || !validArgs(args) {
		return errStep
	}

	if err := prepareWorkspace(); err != nil {
		return err
	}

	if step == versionStep {
		return versionFile()
	}

	cycle, err := config(ctx)
	if err != nil {
		return err
	}

	return cycle.execute(ctx, args)
}

func prepareWorkspace() error {
	const private = 0o700

	if err := os.MkdirAll(workDir, private); err != nil {
		return fmt.Errorf("create UCI workspace: %w", err)
	}

	info, err := os.Lstat(workDir)
	if err != nil || !info.IsDir() {
		return errStep
	}

	return nil
}

// Run outside the PR workspace with the controller's read-only token.
func authorizePR(ctx context.Context) error {
	number, err := strconv.Atoi(os.Getenv("CI_COMMIT_PULL_REQUEST"))
	if err != nil || os.Getenv("CI_PIPELINE_EVENT") != "pull_request" {
		return errStep
	}

	forge := &GitHub{Repo: os.Getenv("CI_REPO"), Base: os.Getenv("CI_REPO_DEFAULT_BRANCH"),
		Token: os.Getenv("UCI_REVIEW_TOKEN")}

	return forge.Authorize(ctx, number, os.Getenv(checkCommit), os.Getenv("UCI_TEAM"), os.Getenv("UCI_REVIEW_BOT"))
}

func validArgs(args []string) bool {
	if args[0] == stageStep || args[0] == preflightStep {
		return len(args) == twoArgs
	}

	return len(args) == 1
}

func allowedStep(step string) bool {
	sha, ref := os.Getenv(checkCommit), os.Getenv("CI_COMMIT_REF")
	tag := os.Getenv(tagEnv)

	if step == publishStep {
		return os.Getenv("CI_PIPELINE_EVENT") == "tag" && ValidTag(tag) && commitSHA(sha) && ref == "refs/tags/"+tag
	}

	branch := os.Getenv(checkBranch)
	if !protectedCheck(sha) || ref != "refs/heads/"+branch {
		return false
	}

	return allowedPush(step, branch == os.Getenv("CI_REPO_DEFAULT_BRANCH"))
}

func allowedPush(step string, base bool) bool {
	switch step {
	case planStep, recordStep:
		return true
	case mainStep:
		return base
	case preflightStep, stageStep, sealStep, versionStep, snapshotStep:
		return !base
	default:
		return false
	}
}

func config(ctx context.Context) (Cycle, error) {
	var cfg settings

	data, err := os.ReadFile(".uci.json")
	if err != nil {
		return Cycle{}, fmt.Errorf("read UCI settings: %w", err)
	}

	if err = json.Unmarshal(data, &cfg); err != nil {
		return Cycle{}, fmt.Errorf("decode UCI settings: %w", err)
	}

	tree, err := checkedTree(ctx, os.Getenv(checkCommit))
	if err != nil {
		return Cycle{}, err
	}

	store, err := registryFromEnv(storeEnv)
	if err != nil {
		return Cycle{}, err
	}

	forge := &GitHub{Repo: os.Getenv("CI_REPO"), Base: os.Getenv("CI_REPO_DEFAULT_BRANCH"), Token: os.Getenv("UCI_TOKEN")}

	return Cycle{Forge: forge, Store: store, Commit: os.Getenv(checkCommit), Tree: tree,
		Owner: os.Getenv("UCI_CANDIDATE_OWNER"), Environment: cfg.Environment, Images: cfg.Images, Files: cfg.Files}, nil
}

func checkedTree(ctx context.Context, expected string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD", "HEAD^{tree}")

	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("inspect checkout: %w", err)
	}

	fields := strings.Fields(string(out))
	if len(fields) != 2 || fields[0] != expected || !commitSHA(fields[1]) {
		return "", errStep
	}

	return fields[1], nil
}

func registryFromEnv(prefix string) (*Registry, error) {
	return NewRegistry(os.Getenv(prefix), os.Getenv(prefix+"_USERNAME"), os.Getenv(prefix+"_PASSWORD"))
}

func (c Cycle) execute(ctx context.Context, args []string) error {
	switch args[0] {
	case planStep:
		return c.Forge.PlanChecks(ctx, c.Store, c.Commit, c.Tree, c.Environment)
	case recordStep:
		return c.Forge.RecordChecks(ctx, c.Store, c.Commit, c.Tree, c.Environment)
	case mainStep:
		return c.Main(ctx)
	case preflightStep, stageStep:
		return c.imageStep(ctx, args[0], args[1])
	case snapshotStep:
		return c.snapshot(ctx)
	case sealStep:
		return c.sealCandidate(ctx)
	case publishStep:
		return c.deliver(ctx)
	default:
		return errStep
	}
}

func (c Cycle) sealCandidate(ctx context.Context) error {
	tag, _, err := releaseNotes()
	if err != nil {
		return err
	}

	hash, err := c.Seal(ctx, tag)
	if err == nil {
		log.Printf("Candidate %s %s", tag, hash)
	}

	return err
}

func (c Cycle) deliver(ctx context.Context) error {
	if len(c.Images) > 0 {
		dest, err := registryFromEnv(publicEnv)
		if err != nil {
			return err
		}

		if dest.prefix == c.Store.prefix {
			return errStep
		}

		c.Public = dest
	}

	return c.Publish(ctx, os.Getenv(tagEnv))
}

func versionFile() error {
	tag, _, err := releaseNotes()
	if err != nil {
		return err
	}

	data := "CI_COMMIT_TAG=" + tag + "\nCI_COMMIT_REF=refs/tags/" + tag + "\n"
	if err = os.WriteFile(".uci/version.env", []byte(data), assetMode); err != nil {
		return fmt.Errorf("write candidate metadata: %w", err)
	}

	return nil
}
