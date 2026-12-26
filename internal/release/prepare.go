package release

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	pullState    = "state"
	changeFile   = "CHANGELOG.md"
	changeHeader = "# Changelog"
	releaseTitle = "🎉 Release "
)

var (
	errHistory          = errors.New("cannot establish release history")
	errUnexpectedBranch = errors.New("unexpected release branch contents")
	errMoved            = errors.New("branch changed during release preparation")
)

// Version returns the first stable release heading in a generated changelog.
func Version(changelog string) (string, error) {
	for line := range strings.Lines(changelog) {
		if !strings.HasPrefix(line, "## ") {
			continue
		}

		version, _, found := strings.Cut(strings.TrimPrefix(line, "## ["), "](")
		if found && ValidTag("v"+version) {
			return "v" + version, nil
		}

		break
	}

	return "", errHistory
}

type changeRef struct {
	SHA string
}

type changeCommit struct {
	Message string
	Tree    changeRef
	Parents []changeRef
}

type changeSet struct {
	lines        []string
	major, minor bool
}

func (changes *changeSet) add(repo string, pull githubPull) {
	for _, label := range pull.Labels {
		switch label.Name {
		case "breaking":
			changes.major = true
		case "feature", "feature 🚀️", "enhancement", "refactor", "enhancement 👆️":
			changes.minor = true
		}
	}

	title := strings.Join(strings.Fields(pull.Title), " ")
	line := fmt.Sprintf("- %s [[#%d](https://github.com/%s/pull/%d)]", title, pull.Number, repo, pull.Number)
	changes.lines = append(changes.lines, line)
}

func (changes *changeSet) next(tag string) (string, error) {
	var major, minor, patch uint32

	if !ValidTag(tag) {
		return "", errHistory
	}

	if _, err := fmt.Sscanf(tag, "v%d.%d.%d", &major, &minor, &patch); err != nil {
		return "", fmt.Errorf("read previous release: %w", err)
	}

	const limit = 1<<32 - 1

	if max(major, minor, patch) == limit {
		return "", errHistory
	}

	switch {
	case major == 0 && minor == 0:
		minor, patch = 1, 0
	case changes.major:
		major, minor, patch = major+1, 0, 0
	case changes.minor:
		minor, patch = minor+1, 0
	default:
		patch++
	}

	return fmt.Sprintf("v%d.%d.%d", major, minor, patch), nil
}

func (g *GitHub) changelog(ctx context.Context, sha string) (string, error) {
	var file struct {
		Content string
	}

	err := g.Do(ctx, http.MethodGet, "/contents/"+changeFile+"?ref="+sha, nil, &file)
	if errors.Is(err, ErrNotFound) {
		return changeHeader + "\n", nil
	}

	if err != nil {
		return "", fmt.Errorf("get changelog: %w", err)
	}

	body, err := base64.StdEncoding.DecodeString(file.Content)
	if err != nil {
		return "", fmt.Errorf("decode changelog: %w", err)
	}

	if !strings.HasPrefix(string(body), changeHeader+"\n") {
		return "", errHistory
	}

	return string(body), nil
}

func (g *GitHub) previous(ctx context.Context, log string) (string, string, error) {
	if strings.TrimSpace(log) == changeHeader {
		var tags []struct{ Ref string }

		if err := g.Do(ctx, http.MethodGet, "/git/matching-refs/tags/v", nil, &tags); err != nil {
			return "", "", err
		}

		if len(tags) != 0 {
			return "", "", errHistory
		}

		return "v0.0.0", "", nil
	}

	tag, err := Version(log)
	if err != nil {
		return "", "", err
	}

	sha, err := g.Lookup(ctx, tag)
	if err != nil || sha == "" {
		return "", "", fmt.Errorf("previous release %s: %w", tag, errors.Join(errHistory, err))
	}

	return tag, sha, nil
}

// Only first-parent merges into Base belong in this release. A later
// release commit without its tag must never be counted as a normal change.
func (g *GitHub) collect(ctx context.Context, from, tip string) (changeSet, error) {
	var changes changeSet

	for tip != from {
		var commit changeCommit

		if err := g.Do(ctx, http.MethodGet, "/git/commits/"+tip, nil, &commit); err != nil {
			return changes, fmt.Errorf("read history: %w", err)
		}

		if err := g.addChange(ctx, &changes, tip, commit.Message); err != nil {
			return changes, err
		}

		if len(commit.Parents) == 0 {
			if from != "" {
				return changes, errHistory
			}

			break
		}

		tip = commit.Parents[0].SHA
	}

	return changes, nil
}

func (g *GitHub) addChange(ctx context.Context, changes *changeSet, sha, message string) error {
	pulls, err := githubList[githubPull](ctx, g, "/commits/"+sha+"/pulls")
	if err != nil {
		return fmt.Errorf("read changes: %w", err)
	}

	for _, pull := range pulls {
		if pull.Base.Ref == g.Base && pull.MergeSHA == sha && !pull.MergedAt.IsZero() {
			if g.releasePR(pull) {
				return errHistory
			}

			changes.add(g.Repo, pull)

			return nil
		}
	}

	title, _, _ := strings.Cut(message, "\n")
	line := fmt.Sprintf("- %s ([commit](https://github.com/%s/commit/%s))", title, g.Repo, sha)
	changes.lines = append(changes.lines, line)

	return nil
}

type proposal struct {
	base, branch, tag, section, log string
}

func (g *GitHub) plan(ctx context.Context, sha string) (proposal, error) {
	body, err := g.changelog(ctx, sha)
	if err != nil {
		return proposal{}, err
	}

	prev, from, err := g.previous(ctx, body)
	if err != nil {
		return proposal{}, err
	}

	changes, err := g.collect(ctx, from, sha)
	if err != nil || len(changes.lines) == 0 {
		return proposal{}, err
	}

	tag, err := changes.next(prev)
	if err != nil {
		return proposal{}, err
	}

	section := fmt.Sprintf("## [%s](https://github.com/%s/releases/tag/%s)\n\n%s",
		tag[1:], g.Repo, tag, strings.Join(changes.lines, "\n"))
	history := strings.TrimSpace(strings.TrimPrefix(body, changeHeader))
	log := strings.TrimSpace(changeHeader+"\n\n"+section+"\n\n"+history) + "\n"

	return proposal{base: sha, branch: "next-release/" + g.Base, tag: tag, section: section, log: log}, nil
}

func (g *GitHub) checkTip(ctx context.Context, branch, expected string) error {
	sha, err := g.ref(ctx, "heads/"+branch)
	if err != nil {
		return err
	}

	if sha == "" || sha != expected {
		return fmt.Errorf("%w: %s", errMoved, branch)
	}

	return nil
}

func (g *GitHub) parents(ctx context.Context, base, tip string) ([]string, error) {
	if tip == "" || tip == base {
		return []string{base}, nil
	}

	var diff struct {
		Status string
		Files  []struct {
			Name   string `json:"filename"`
			Status string `json:"status"`
		}
	}

	if err := g.Do(ctx, http.MethodGet, "/compare/"+base+"..."+tip, nil, &diff); err != nil {
		return nil, fmt.Errorf("check release branch: %w", err)
	}

	if diff.Status == "behind" || diff.Status == "identical" {
		return []string{base}, nil
	}

	if len(diff.Files) != 1 || diff.Files[0].Name != changeFile || diff.Files[0].Status == "renamed" {
		return nil, errUnexpectedBranch
	}

	return []string{base, tip}, nil
}

func (g *GitHub) newTree(ctx context.Context, plan proposal) (string, error) {
	var base changeCommit

	if err := g.Do(ctx, http.MethodGet, "/git/commits/"+plan.base, nil, &base); err != nil {
		return "", fmt.Errorf("read base tree: %w", err)
	}

	if !commitSHA(base.Tree.SHA) {
		return "", errHistory
	}

	entry := map[string]string{"path": changeFile, "mode": "100644", "type": "blob", "content": plan.log}
	payload := map[string]any{"base_tree": base.Tree.SHA, "tree": []map[string]string{entry}}

	var result changeRef

	if err := g.Do(ctx, http.MethodPost, "/git/trees", payload, &result); err != nil {
		return "", fmt.Errorf("create release tree: %w", err)
	}

	if !commitSHA(result.SHA) {
		return "", errHistory
	}

	return result.SHA, nil
}

func (g *GitHub) updateBranch(ctx context.Context, plan proposal, old string) (string, error) {
	parents, err := g.parents(ctx, plan.base, old)
	if err != nil {
		return "", err
	}

	tree, err := g.newTree(ctx, plan)
	if err != nil {
		return "", err
	}

	if old != "" {
		var tip changeCommit

		if err := g.Do(ctx, http.MethodGet, "/git/commits/"+old, nil, &tip); err != nil {
			return "", fmt.Errorf("inspect release commit: %w", err)
		}

		if tip.Tree.SHA == tree && len(tip.Parents) > 0 && tip.Parents[0].SHA == plan.base {
			return old, g.checkDraftHead(ctx, plan.branch, old)
		}

		if len(parents) > 1 && !strings.HasPrefix(tip.Message, releaseTitle) {
			return "", errUnexpectedBranch
		}
	}

	return g.writeBranch(ctx, plan, tree, parents, old)
}

// Commit statuses survive closing a PR, but the sealed manifest belongs to its
// original PR number. Refuse to reuse that head for a replacement PR.
func (g *GitHub) checkDraftHead(ctx context.Context, branch, tip string) error {
	owner, _, _ := strings.Cut(g.Repo, "/")
	query := url.Values{pullState: {"closed"}, "base": {g.Base}, "head": {owner + ":" + branch}}

	closed, err := githubList[githubPull](ctx, g, "/pulls?"+query.Encode())
	if err != nil {
		return fmt.Errorf("check previous release PRs: %w", err)
	}

	for _, pull := range closed {
		if pull.Head.SHA == tip && g.releasePR(pull) {
			return fmt.Errorf("%w: reopen release PR #%d or prepare a new revision", errUnexpectedBranch, pull.Number)
		}
	}

	return nil
}

func (g *GitHub) writeBranch(
	ctx context.Context, plan proposal, tree string, parents []string, old string,
) (string, error) {
	payload := map[string]any{"message": releaseTitle + plan.tag[1:], "tree": tree, "parents": parents}

	var result changeRef

	if err := g.Do(ctx, http.MethodPost, "/git/commits", payload, &result); err != nil {
		return "", fmt.Errorf("create release commit: %w", err)
	}

	if !commitSHA(result.SHA) {
		return "", errHistory
	}

	if err := g.checkTip(ctx, g.Base, plan.base); err != nil {
		return "", err
	}

	return g.advance(ctx, plan.branch, old, result.SHA)
}

func (g *GitHub) advance(ctx context.Context, branch, old, target string) (string, error) {
	method, path := http.MethodPatch, "/git/refs/heads/"+branch
	request := map[string]any{keySHA: target, "force": false}

	if old == "" {
		method, path = http.MethodPost, "/git/refs"
		request = map[string]any{keySHA: target, "ref": "refs/heads/" + branch}
	}

	if err := g.Do(ctx, method, path, request, nil); err != nil {
		return "", fmt.Errorf("advance release branch: %w", err)
	}

	return target, nil
}

func (g *GitHub) openDraft(ctx context.Context, plan proposal, tip string) error {
	owner, _, _ := strings.Cut(g.Repo, "/")
	query := url.Values{pullState: {pullOpen}, "base": {g.Base}, "head": {owner + ":" + plan.branch}}

	pulls, err := githubList[githubPull](ctx, g, "/pulls?"+query.Encode())
	if err != nil {
		return fmt.Errorf("find release PR: %w", err)
	}

	if err := g.checkTip(ctx, plan.branch, tip); err != nil {
		return err
	}

	method, path := http.MethodPost, "/pulls"
	payload := map[string]any{"title": releaseTitle + plan.tag[1:], "body": plan.section}

	switch {
	case len(pulls) == 0:
		payload["head"], payload["base"], payload["draft"] = plan.branch, g.Base, true
	case len(pulls) == 1 && g.releasePR(pulls[0]) && pulls[0].Head.SHA == tip:
		method, path = http.MethodPatch, fmt.Sprintf("/pulls/%d", pulls[0].Number)
	default:
		return errUnexpectedBranch
	}

	if err := g.Do(ctx, method, path, payload, nil); err != nil {
		return fmt.Errorf("update release PR: %w", err)
	}

	return nil
}

// Prepare maintains the cumulative release PR. It cannot publish or tag.
func (g *GitHub) Prepare(ctx context.Context, sha string) error {
	if !commitSHA(sha) || g.Base == "" {
		return errInput
	}

	if err := g.checkTip(ctx, g.Base, sha); err != nil {
		return err
	}

	plan, err := g.plan(ctx, sha)
	if err != nil || plan.tag == "" {
		return err
	}

	old, err := g.ref(ctx, "heads/"+plan.branch)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	tip, err := g.updateBranch(ctx, plan, old)
	if err != nil {
		return err
	}

	if err := g.checkTip(ctx, g.Base, sha); err != nil {
		return err
	}

	return g.openDraft(ctx, plan, tip)
}
