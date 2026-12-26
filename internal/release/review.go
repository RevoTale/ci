package release

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const (
	pullOpen        = "open"
	approvedReview  = "APPROVED"
	changesReview   = "CHANGES_REQUESTED"
	dismissedReview = "DISMISSED"
	githubUser      = "User"
	githubBot       = "Bot"
)

type reviewer struct {
	Login, Type string
	ID          int64
}

type reviewTeam map[int64]bool

type pullReview struct {
	State  string
	Commit string `json:"commit_id"` //nolint:tagliatelle // GitHub REST field name.
	User   reviewer
}

// Authorize checks an immutable PR head from an isolated controller. The caller
// separately requires successful pre-build checks and must build exactly expected.
func (g *GitHub) Authorize(ctx context.Context, number int, expected, team, bot string) error {
	if !g.validRequest(number, expected) {
		return errInput
	}

	path := "/pulls/" + strconv.Itoa(number)

	pull, err := g.reviewHead(ctx, path, number, expected)
	if err != nil {
		return err
	}

	if g.reservedFork(pull) {
		return errUnverified
	}

	if err = g.containsBase(ctx, pull); err != nil {
		return err
	}

	if err = g.reviewPermission(ctx, pull, path, team, bot); err != nil {
		return err
	}

	return g.verifyReviewedHead(ctx, path, pull)
}

func (g *GitHub) verifyReviewedHead(ctx context.Context, path string, pull githubPull) error {
	expected := pull.Head.SHA

	if g.releasePR(pull) {
		if err := g.candidateStatus(ctx, expected, os.Getenv("UCI_CANDIDATE_OWNER"), "", pull.MergedAt); err != nil {
			return err
		}
	}

	current, err := g.reviewHead(ctx, path, pull.Number, expected)
	if err != nil || !pull.sameRevision(current) {
		return errors.Join(errUnverified, err)
	}

	return nil
}

func (g *GitHub) validRequest(number int, expected string) bool {
	return number > 0 && commitSHA(expected) && g.Token != "" && g.Base != ""
}

func (g *GitHub) reservedFork(pull githubPull) bool {
	return pull.Head.Ref == "next-release/"+g.Base && !g.releasePR(pull)
}

func (pull githubPull) sameRevision(current githubPull) bool {
	return current.Base.SHA == pull.Base.SHA && current.Head == pull.Head && current.User == pull.User
}

func (g *GitHub) reviewHead(ctx context.Context, path string, number int, expected string) (githubPull, error) {
	var pull githubPull

	if err := g.Do(ctx, http.MethodGet, path, nil, &pull); err != nil {
		return pull, err
	}

	if pull.Number != number || pull.State != pullOpen || pull.Merged || pull.Base.Ref != g.Base ||
		!strings.EqualFold(pull.Base.Repo.FullName, g.Repo) || pull.Head.SHA != expected ||
		pull.User.ID <= 0 || pull.Head.Ref == "" {
		return pull, errUnverified
	}

	return pull, nil
}

func (g *GitHub) reviewPermission(ctx context.Context, pull githubPull, path, team, bot string) error {
	members, err := g.reviewMembers(ctx, team)
	if err != nil {
		return err
	}

	reviews, err := githubList[pullReview](ctx, g, path+"/reviews")
	if err != nil {
		return err
	}

	human, automatic := members.approvals(reviews, pull, bot)
	if human {
		return nil
	}

	if !automatic || !members.includes(pull.User) || !strings.EqualFold(pull.Head.Repo.FullName, g.Repo) {
		return errUnverified
	}

	return g.internalChanges(ctx, members, pull, path)
}

func (members reviewTeam) includes(user reviewer) bool {
	return user.ID > 0 && user.Type == githubUser && members[user.ID]
}

// Reviews arrive chronologically. A human override must follow the bot's
// objection. Human change requests remain blocking until cleared individually.
func (members reviewTeam) approvals(reviews []pullReview, pull githubPull, bot string) (bool, bool) {
	votes := make(map[int64]bool)

	var automatic bool

	for _, review := range reviews {
		user := review.User
		current := review.Commit == pull.Head.SHA

		switch {
		case current && user.isBot(bot):
			automatic = review.botDecision(votes, automatic)
		case members.includes(user) && user.ID != pull.User.ID:
			review.vote(votes, current)
		}
	}

	for _, approved := range votes {
		if !approved {
			return false, false
		}
	}

	return len(votes) > 0, automatic
}

func (review pullReview) botDecision(votes map[int64]bool, previous bool) bool {
	switch review.State {
	case approvedReview:
		return true
	case changesReview:
		clearApprovals(votes)

		return false
	case dismissedReview:
		return false
	default:
		return previous
	}
}

func (user reviewer) isBot(login string) bool {
	return login != "" && user.Type == githubBot && strings.EqualFold(user.Login, login)
}

func clearApprovals(votes map[int64]bool) {
	for id, approved := range votes {
		if approved {
			delete(votes, id)
		}
	}
}

func (review pullReview) vote(votes map[int64]bool, current bool) {
	switch review.State {
	case changesReview:
		votes[review.User.ID] = false
	case approvedReview:
		if current {
			votes[review.User.ID] = true
		}
	case dismissedReview:
		delete(votes, review.User.ID)
	}
}

func (g *GitHub) reviewMembers(ctx context.Context, team string) (reviewTeam, error) {
	owner, _, _ := strings.Cut(g.Repo, "/")

	if org, slug, found := strings.Cut(team, "/"); found && strings.EqualFold(org, owner) {
		team = slug
	}

	safe := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

	if !safe.MatchString(team) || !safe.MatchString(owner) {
		return nil, errInput
	}

	members := make(reviewTeam)
	endpoint := "/orgs/" + owner + "/teams/" + team + "/members?per_page=100&page="

	for page := 1; ; page++ {
		users, err := g.memberPage(ctx, endpoint+strconv.Itoa(page))
		if err != nil {
			return nil, err
		}

		for _, user := range users {
			members[user.ID] = user.Type == githubUser
		}

		if len(users) < githubPageSize {
			return members, nil
		}
	}
}

// Organization membership is outside the repository-relative API.
func (g *GitHub) memberPage(ctx context.Context, endpoint string) ([]reviewer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com", nil)
	if err != nil {
		return nil, fmt.Errorf("create GitHub team request: %w", err)
	}

	req.URL.Path, req.URL.RawQuery, _ = strings.Cut(endpoint, "?")

	var users []reviewer
	if err = g.sendAuthenticated(req, &users); err != nil {
		return nil, err
	}

	return users, nil
}

type reviewCommit struct {
	Author, Committer reviewer
	SHA               string
	Commit            struct {
		Message      string
		Verification struct{ Verified bool }
	}
}

type branchActivity struct {
	Ref, Before, After string
	Kind               string `json:"activity_type"` //nolint:tagliatelle // GitHub REST field name.
	Actor              reviewer
}

func (g *GitHub) internalChanges(ctx context.Context, members reviewTeam, pull githubPull, path string) error {
	commits, err := githubList[reviewCommit](ctx, g, path+"/commits")
	if err != nil {
		return err
	}

	if !members.signed(commits, pull) {
		return errUnverified
	}

	var updates []branchActivity

	query := "/activity?direction=desc&per_page=100&ref=" + url.QueryEscape("refs/heads/"+pull.Head.Ref)

	if err := g.Do(ctx, http.MethodGet, query, nil, &updates); err != nil {
		return err
	}

	if !members.trustedPushes(updates, pull) {
		return errUnverified
	}

	return nil
}

// A verified committer signature alone cannot establish a different author's identity.
func (members reviewTeam) signed(commits []reviewCommit, pull githubPull) bool {
	if len(commits) == 0 || len(commits) != pull.Commits || commits[len(commits)-1].SHA != pull.Head.SHA {
		return false
	}

	seen := make(map[string]bool)

	for _, item := range commits {
		if !members.signedCommit(item) || !commitSHA(item.SHA) || seen[item.SHA] {
			return false
		}

		seen[item.SHA] = true
	}

	return true
}

func (members reviewTeam) signedCommit(item reviewCommit) bool {
	return item.Commit.Verification.Verified && item.Author == item.Committer &&
		members.includes(item.Author) && !strings.Contains(strings.ToLower(item.Commit.Message), "co-authored-by:")
}

// Require an unbroken chain of observed push actors back to the base or
// branch creation. Unknown origins, force pushes and long histories need a human.
func (members reviewTeam) trustedPushes(updates []branchActivity, pull githubPull) bool {
	const empty = "0000000000000000000000000000000000000000"

	next := pull.Head.SHA

	for _, update := range updates {
		if update.Ref != "refs/heads/"+pull.Head.Ref || update.After != next || !members.includes(update.Actor) {
			return false
		}

		if update.Kind == "branch_creation" {
			return update.Before == empty
		}

		if update.Kind != "push" || !commitSHA(update.Before) {
			return false
		}

		next = update.Before

		if next == pull.Base.SHA {
			return true
		}
	}

	return false
}
