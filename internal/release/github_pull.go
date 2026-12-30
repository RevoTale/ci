package release

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const pullOpen = "open"

type githubBranch struct {
	SHA, Ref string
	Repo     struct {
		FullName string `json:"full_name"` //nolint:tagliatelle // GitHub REST field name.
	}
}

type githubPull struct {
	MergedAt     time.Time `json:"merged_at"` //nolint:tagliatelle // GitHub REST field name.
	Head, Base   githubBranch
	Title, State string
	MergeSHA     string `json:"merge_commit_sha"` //nolint:tagliatelle // GitHub REST field name.
	Labels       []struct{ Name string }
	Number       int
	Merged       bool
}

func (g *GitHub) releaseBranch() string {
	return "next-release/" + g.Base
}

func (g *GitHub) releasePulls(ctx context.Context, state string) ([]githubPull, error) {
	owner, _, _ := strings.Cut(g.Repo, "/")
	query := url.Values{"state": {state}, "base": {g.Base}, "head": {owner + ":" + g.releaseBranch()}}

	return githubList[githubPull](ctx, g, "/pulls?"+query.Encode())
}

// Candidate accepts an open same-repository release PR containing the current base.
func (g *GitHub) Candidate(ctx context.Context, sha string) (Source, error) {
	if !commitSHA(sha) {
		return Source{}, errInput
	}

	pulls, err := g.releasePulls(ctx, pullOpen)
	if err != nil {
		return Source{}, err
	}

	if len(pulls) != 1 || !g.releasePR(pulls[0]) || pulls[0].Head.SHA != sha || pulls[0].State != pullOpen {
		return Source{}, errUnverified
	}

	if err := g.containsBase(ctx, pulls[0]); err != nil {
		return Source{}, err
	}

	return g.source(ctx, pulls[0], sha)
}

// Merged identifies the PR that introduced this push. Ordinary merged PRs return a zero Merge.
func (g *GitHub) Merged(ctx context.Context, sha string) (Merge, error) {
	if !commitSHA(sha) {
		return Merge{}, errInput
	}

	pull, err := g.introducedBy(ctx, sha)
	if err != nil {
		return Merge{}, err
	}

	if pull.Head.Ref != g.releaseBranch() {
		return Merge{}, nil
	}

	if !g.releasePR(pull) {
		return Merge{}, errUnverified
	}

	source, err := g.source(ctx, pull, sha)
	if err != nil {
		return Merge{}, err
	}

	return Merge{Source: source, Merged: true, SHA: sha, MergedAt: pull.MergedAt}, nil
}

func (g *GitHub) releasePR(pull githubPull) bool {
	return pull.Number > 0 && g.Base != "" && pull.Base.Ref == g.Base && pull.Head.Ref == g.releaseBranch() &&
		strings.EqualFold(pull.Head.Repo.FullName, g.Repo) && strings.EqualFold(pull.Base.Repo.FullName, g.Repo) &&
		commitSHA(pull.Head.SHA)
}

func (g *GitHub) source(ctx context.Context, pull githubPull, sha string) (Source, error) {
	var commit struct {
		SHA  string
		Tree struct{ SHA string }
	}

	if err := g.Do(ctx, http.MethodGet, "/git/commits/"+sha, nil, &commit); err != nil {
		return Source{}, err
	}

	if commit.SHA != sha || !commitSHA(commit.Tree.SHA) {
		return Source{}, errUnverified
	}

	return Source{Repo: g.Repo, Base: g.Base, HeadSHA: pull.Head.SHA, Number: pull.Number, Tree: commit.Tree.SHA}, nil
}

func (g *GitHub) containsBase(ctx context.Context, pull githubPull) error {
	base, err := g.ref(ctx, "heads/"+g.Base)
	if err != nil {
		return err
	}

	var comparison struct {
		Status string
		Merge  struct{ SHA string } `json:"merge_base_commit"` //nolint:tagliatelle // GitHub REST field name.
	}

	path := "/compare/" + base + "..." + pull.Head.SHA + "?per_page=1"
	if err := g.Do(ctx, http.MethodGet, path, nil, &comparison); err != nil {
		return err
	}

	// A long-lived release PR can report an older base.sha after its head updates.
	// Compare the exact candidate against the live branch tip instead.
	if comparison.Status != "ahead" || comparison.Merge.SHA != base {
		return errUnverified
	}

	return nil
}

func (g *GitHub) introducedBy(ctx context.Context, sha string) (githubPull, error) {
	pulls, err := githubList[githubPull](ctx, g, "/commits/"+sha+"/pulls")
	if err != nil {
		return githubPull{}, err
	}

	number, err := mergedNumber(pulls, sha, g.Base)
	if err != nil {
		return githubPull{}, err
	}

	var pull githubPull

	if err := g.Do(ctx, http.MethodGet, "/pulls/"+strconv.Itoa(number), nil, &pull); err != nil {
		return githubPull{}, err
	}

	if pull.Number != number || !pull.Merged || pull.MergedAt.IsZero() || pull.MergeSHA != sha ||
		pull.Base.Ref != g.Base || pull.State != "closed" {
		return githubPull{}, errUnverified
	}

	return pull, nil
}

func mergedNumber(pulls []githubPull, sha, base string) (int, error) {
	var number int

	for _, pull := range pulls {
		if pull.MergeSHA == sha && !pull.MergedAt.IsZero() && pull.Base.Ref == base {
			if number != 0 || pull.Number <= 0 {
				return 0, errUnverified
			}

			number = pull.Number
		}
	}

	if number == 0 {
		return 0, fmt.Errorf("%w: no merged PR for %s", errUnverified, sha)
	}

	return number, nil
}
