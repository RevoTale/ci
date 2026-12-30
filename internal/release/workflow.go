package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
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
	restoreStep   = "restore"
	filesStep     = "files"
	pendingStep   = "pending"
	failureStep   = "failure"
	sealStep      = "seal"
	retireStep    = "retire"
	publishStep   = "publish"
	tagEnv        = "CI_COMMIT_TAG"
	pushEvent     = "push"
	tagEvent      = "tag"
	commitRef     = "CI_COMMIT_REF"
	pipelineEvent = "CI_PIPELINE_EVENT"
	storeEnv      = "UCI_STORE"
	publicEnv     = "UCI_PUBLIC"
)

var errStep = errors.New("operation not permitted for this event or checkout")

type settings struct {
	Environment   string        `json:"environment"`
	ImagePlatform imagePlatform `json:"imagePlatform"`
	Images        []string      `json:"images"`
	Files         []string      `json:"files"`
}

func (s settings) validate() error {
	if s.ImagePlatform != "" && (len(s.Images) == 0 || len(s.ImagePlatform.targets()) == 0) {
		return fmt.Errorf("%w: imagePlatform requires images and linux/amd64 or linux/arm64", errStep)
	}

	return nil
}

// Run executes exactly one operation. Secrets are supplied only to protected steps.
func Run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errStep
	}

	step := args[0]
	if step == "help" {
		log.Print("uci {plan|check|record} {lint|unit} | " +
			"pending | failure | preflight IMAGE | stage IMAGE | restore | files | snapshot | seal | retire | main | publish")

		return nil
	}

	if len(args) == twoArgs && step == "check" {
		return RunCheck(ctx, args[1])
	}

	return runProtected(ctx, args, workflowForge())
}

func runProtected(ctx context.Context, args []string, forge *GitHub) error {
	step := args[0]
	if !allowedStep(step) || !validArgs(args) {
		return errStep
	}

	if err := prepareWorkspace(); err != nil {
		return err
	}

	switch step {
	case filesStep:
		return RunFiles(ctx)
	case pendingStep, failureStep:
		return reportAttempt(ctx, step, forge)
	}

	cycle, err := config(ctx, forge)
	if err != nil {
		return err
	}

	if forge.actions && step == mainStep {
		// This repository already has a changelog on every protected ref.
		step = publishStep
	}

	if err = verifyNotes(ctx, step); err != nil {
		return err
	}

	return cycle.execute(ctx, args)
}

func prepareWorkspace() error {
	return prepareDir(workDir)
}

func prepareDir(path string) error {
	const private = 0o700

	if err := os.MkdirAll(path, private); err != nil {
		return fmt.Errorf("create UCI workspace: %w", err)
	}

	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return errStep
	}

	return nil
}

func validArgs(args []string) bool {
	switch args[0] {
	case stageStep, preflightStep:
		return len(args) == twoArgs
	case planStep, recordStep:
		return len(args) == twoArgs && (args[1] == checkLint || args[1] == checkUnit)
	}

	return len(args) == 1
}

func allowedStep(step string) bool {
	sha, ref := os.Getenv(checkCommit), os.Getenv(commitRef)
	tag := os.Getenv(tagEnv)

	if step == publishStep {
		return os.Getenv(pipelineEvent) == tagEvent && ValidTag(tag) && commitSHA(sha) && ref == "refs/tags/"+tag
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
	case preflightStep, stageStep, sealStep, retireStep, snapshotStep, restoreStep, filesStep, pendingStep, failureStep:
		return !base
	default:
		return false
	}
}

func workflowForge() *GitHub {
	return &GitHub{Repo: os.Getenv("CI_REPO"), Base: os.Getenv("CI_REPO_DEFAULT_BRANCH"), Token: os.Getenv("UCI_TOKEN")}
}

// Status steps need no registry credentials. A replay after merge must not
// replace the attestation needed by a publication retry.
func reportAttempt(ctx context.Context, state string, forge *GitHub) error {
	cycle := Cycle{Forge: forge, Commit: os.Getenv(checkCommit)}

	tree, err := checkedTree(ctx, cycle.Commit)
	if err != nil {
		return err
	}

	cycle.Tree = tree
	if _, err = cycle.revision(ctx); err != nil {
		return err
	}

	return cycle.report(ctx, state, "Candidate verification "+state)
}

func config(ctx context.Context, forge *GitHub) (Cycle, error) {
	var cfg settings

	tree, err := checkedTree(ctx, os.Getenv(checkCommit))
	if err != nil {
		return Cycle{}, err
	}

	data, err := gitInput(ctx, "HEAD:.uci.json")
	if err != nil {
		return Cycle{}, err
	}

	if err = json.Unmarshal(data, &cfg); err != nil {
		return Cycle{}, fmt.Errorf("decode UCI settings: %w", err)
	}

	if err = cfg.validate(); err != nil {
		return Cycle{}, err
	}

	store, err := registryFromEnv(storeEnv)
	if err != nil {
		return Cycle{}, err
	}

	return Cycle{Forge: forge, Store: store, Commit: os.Getenv(checkCommit), Tree: tree,
		Owner: os.Getenv("UCI_CANDIDATE_OWNER"), Environment: cfg.Environment,
		Images: cfg.Images, Files: cfg.Files, ImagePlatform: cfg.ImagePlatform}, nil
}

// Read settings directly from the checked commit, never from files left behind by tests.
func gitInput(ctx context.Context, object string) ([]byte, error) {
	var cmd *exec.Cmd

	switch object {
	case "HEAD:.uci.json":
		cmd = exec.CommandContext(ctx, "git", "--no-replace-objects", "cat-file", "blob", "HEAD:.uci.json")
	case "HEAD:CHANGELOG.md":
		cmd = exec.CommandContext(ctx, "git", "--no-replace-objects", "cat-file", "blob", "HEAD:CHANGELOG.md")
	default:
		return nil, errStep
	}

	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}

	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read committed %s: %w", object, err)
	}

	return data, nil
}

func verifyNotes(ctx context.Context, step string) error {
	switch step {
	case sealStep, retireStep, restoreStep, preflightStep, stageStep, snapshotStep, publishStep:
		data, err := gitInput(ctx, "HEAD:CHANGELOG.md")
		if err != nil {
			return err
		}

		actual, err := os.ReadFile(changeFile)
		if err != nil || !bytes.Equal(data, actual) {
			return fmt.Errorf("changed release notes: %w", errors.Join(errStep, err))
		}
	}

	return nil
}

func checkedTree(ctx context.Context, expected string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "rev-parse", "HEAD", "HEAD^{tree}")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}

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
		return c.Forge.PlanCheck(ctx, c.Store, c.Commit, c.Tree, c.Environment, args[1])
	case recordStep:
		return c.Forge.RecordCheck(ctx, c.Store, c.Commit, c.Tree, c.Environment, args[1])
	case restoreStep:
		return c.Restore(ctx)
	case mainStep:
		return c.Main(ctx)
	case preflightStep, stageStep:
		return c.imageStep(ctx, args[0], args[1])
	case snapshotStep:
		return c.snapshot(ctx)
	case sealStep, retireStep:
		return c.finishCandidate(ctx, args[0])
	case publishStep:
		return c.deliver(ctx)
	default:
		return errStep
	}
}

func (c Cycle) finishCandidate(ctx context.Context, step string) error {
	tag, _, err := releaseNotes()
	if err != nil {
		return err
	}

	if step == retireStep {
		return c.retire(ctx, tag)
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

		user, password := os.Getenv("UCI_CONSUMER_USERNAME"), os.Getenv("UCI_CONSUMER_PASSWORD")
		if password == os.Getenv("UCI_PUBLIC_PASSWORD") {
			return errCredential
		}

		c.Reader, err = releaseReader(dest.prefix, user, password)
		if err != nil {
			return err
		}
	}

	return c.Publish(ctx, os.Getenv(tagEnv))
}

// Only a product build sets PLUGIN_PLATFORMS. Smoke uses the native builder.
func writeBuildEnv(tag string, targets []string) error {
	data := "CI_COMMIT_TAG=" + tag + "\nCI_COMMIT_REF=refs/tags/" + tag + "\n"
	if len(targets) > 0 {
		data += "PLUGIN_PLATFORMS=" + strings.Join(targets, ",") + "\n"
	}

	file, err := os.OpenFile(".uci/version.env", os.O_CREATE|os.O_EXCL|os.O_WRONLY, assetMode)
	if err != nil {
		return fmt.Errorf("create candidate metadata: %w", err)
	}

	_, err = file.WriteString(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("write candidate metadata: %w", err)
	}

	return nil
}
