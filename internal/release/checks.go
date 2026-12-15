package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

const (
	checkCommit     = "CI_COMMIT_SHA"
	checkPipeline   = "CI_PIPELINE_NUMBER"
	checkRepository = "uci/checks"
	checkLint       = "lint"
	checkUnit       = "unit"
	checkBranch     = "CI_COMMIT_BRANCH"
	checkOwner      = "UCI_STATUS_OWNER"
	checkContext    = "ci/woodpecker/pr/validate"
)

type checkRecord struct {
	name, tag string
	data      []byte
}

type checkStore interface {
	Get(ctx context.Context, repo, tag string) ([]byte, error)
	Put(ctx context.Context, repo, tag string, data []byte) (string, error)
}

func checkResult(repo, tree, env, name string) (checkRecord, error) {
	if repo == "" || !commitSHA(tree) || strings.TrimSpace(env) == "" || (name != checkLint && name != checkUnit) {
		return checkRecord{}, errInput
	}

	data, err := json.Marshal([]string{"uci-success-v1", repo, name, tree, env, runtime.GOOS, runtime.GOARCH})
	if err != nil {
		return checkRecord{}, fmt.Errorf("encode check record: %w", err)
	}

	return checkRecord{name: name, tag: fmt.Sprintf("%x", sha256.Sum256(data)), data: data}, nil
}

func protectedCheck(sha string) bool {
	base, branch := os.Getenv("CI_REPO_DEFAULT_BRANCH"), os.Getenv(checkBranch)

	return os.Getenv("CI_PIPELINE_EVENT") == "push" && base != "" &&
		(branch == base || branch == "next-release/"+base) && os.Getenv(checkPipeline) != "" &&
		commitSHA(sha) && sha == os.Getenv(checkCommit)
}

func checkMarker(name string) []byte {
	return []byte(strings.Join([]string{name, os.Getenv(checkCommit), os.Getenv(checkPipeline),
		os.Getenv("CI_PIPELINE_RERUNS")}, "/"))
}

// PlanCheck runs in a fresh workspace for a single protected matrix job.
func (g *GitHub) PlanCheck(ctx context.Context, registry checkStore, sha, tree, env, name string) error {
	if !protectedCheck(sha) {
		return errUnverified
	}

	record, err := checkResult(g.Repo, tree, env, name)
	if err != nil {
		return err
	}

	if err := freshCheckPlan(); err != nil {
		return err
	}

	trusted := os.Getenv(checkBranch) == g.Base && os.Getenv(checkOwner) != "" && g.checkedPR(ctx, sha, tree)

	if trusted || record.cached(ctx, registry) {
		if err := os.WriteFile(markerPath(record.name), checkMarker(record.name), assetMode); err != nil {
			return fmt.Errorf("write check plan: %w", err)
		}
	}

	return nil
}

func markerPath(name string) string {
	if name == checkLint {
		return ".uci/skip-lint"
	}

	return ".uci/skip-unit"
}

func freshCheckPlan() error {
	info, err := os.Lstat(".uci")
	if err != nil || !info.IsDir() {
		return errUnverified
	}

	for _, name := range []string{checkLint, checkUnit} {
		if _, err := os.Lstat(markerPath(name)); !errors.Is(err, os.ErrNotExist) {
			return errUnverified
		}
	}

	return nil
}

func (r checkRecord) cached(ctx context.Context, registry checkStore) bool {
	data, err := registry.Get(ctx, checkRepository, r.tag)

	return err == nil && bytes.Equal(data, r.data)
}

// RecordCheck runs only after the named check passed on a protected push.
func (g *GitHub) RecordCheck(ctx context.Context, registry checkStore, sha, tree, env, name string) error {
	if !protectedCheck(sha) {
		return errUnverified
	}

	record, err := checkResult(g.Repo, tree, env, name)
	if err != nil {
		return err
	}

	if _, err := registry.Put(ctx, checkRepository, record.tag, record.data); err != nil {
		return fmt.Errorf("record %s: %w", name, err)
	}

	return nil
}

func (g *GitHub) checkedPR(ctx context.Context, sha, tree string) bool {
	pulls, err := githubList[githubPull](ctx, g, "/commits/"+sha+"/pulls")
	if err != nil {
		return false
	}

	pull, err := g.introducedBy(ctx, sha, pulls)
	if err != nil || !g.ordinaryPR(pull) {
		return false
	}

	source, err := g.source(ctx, pull, pull.Head.SHA)
	if err != nil || source.Tree != tree {
		return false
	}

	statuses, err := githubList[checkStatus](ctx, g, "/commits/"+pull.Head.SHA+"/statuses")

	return err == nil && trustedValidation(statuses)
}

func (g *GitHub) ordinaryPR(pull githubPull) bool {
	return pull.Head.Ref != "" && pull.Head.Ref != "next-release/"+g.Base && commitSHA(pull.Head.SHA) &&
		strings.EqualFold(pull.Head.Repo.FullName, g.Repo) && strings.EqualFold(pull.Base.Repo.FullName, g.Repo)
}

type checkStatus struct {
	Creator        struct{ Login string }
	Context, State string
	TargetURL      string `json:"target_url"` //nolint:tagliatelle // GitHub REST field name.
}

// GitHub returns statuses newest first. Never fall back to an older success.
func trustedValidation(statuses []checkStatus) bool {
	owner := os.Getenv(checkOwner)

	for _, status := range statuses {
		if status.Context == checkContext {
			return owner != "" && strings.EqualFold(status.Creator.Login, owner) &&
				status.State == successState && trustedTarget(status.TargetURL)
		}
	}

	return false
}

func trustedTarget(target string) bool {
	system := strings.TrimSuffix(os.Getenv("CI_SYSTEM_URL"), "/")
	repo := os.Getenv("CI_REPO_ID")

	if !strings.HasPrefix(system, "https://") || !regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(repo) {
		return false
	}

	prefix := system + "/repos/" + repo + "/pipeline/"

	return strings.HasPrefix(target, prefix) && regexp.MustCompile(`^[1-9][0-9]*/[1-9][0-9]*$`).
		MatchString(strings.TrimPrefix(target, prefix))
}

// RunCheck forwards no CI credentials to the repository's tasks.
func RunCheck(ctx context.Context, name string) error {
	var cmd *exec.Cmd

	switch name {
	case checkLint:
		cmd = exec.CommandContext(ctx, "task", checkLint)
	case checkUnit:
		cmd = exec.CommandContext(ctx, "task", "test:unit")
	default:
		return errInput
	}

	if skipCheck(name) {
		log.Print("Reusing the verified result for this step")

		return nil
	}

	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run %s: %w", name, err)
	}

	return nil
}

func skipCheck(name string) bool {
	if !protectedCheck(os.Getenv(checkCommit)) {
		return false
	}

	marker, err := os.ReadFile(markerPath(name))

	return err == nil && bytes.Equal(marker, checkMarker(name))
}
