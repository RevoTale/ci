package release

import (
	"errors"
	"strings"
	"testing"
)

const (
	reviewBot     = "robot[bot]"
	reviewSlug    = "trusted"
	reviewPath    = "/pulls/15"
	reviewBranch  = "refs/heads/feature"
	reviewAuthor  = `{"id":1,"type":"User","login":"author"}`
	reviewHuman   = `{"id":2,"type":"User","login":"reviewer"}`
	reviewRobot   = `{"id":3,"type":"Bot","login":"robot[bot]"}`
	reviewApprove = `,"state":"APPROVED","commit_id":"` + head + `"}`
	reviewCompare = `{"status":"ahead","merge_base_commit":{"sha":"` + later + `"}}`
)

func reviewOpen() string {
	return strings.Replace(githubPullJSON, "next-release/main", "feature", 1) +
		`,"user":` + reviewAuthor + `,"state":"open","commits":1}`
}

func reviewFixture(t *testing.T, pull, reviews string, extra ...githubExchange) *GitHub {
	t.Helper()

	const fixed = 5

	steps := make([]githubExchange, 0, fixed+len(extra))
	steps = append(steps,
		githubGet(reviewPath, pull),
		prepareHead(testBase, later),
		githubGet("/compare/"+later+"..."+head, reviewCompare),
		githubGet("/orgs/RevoTale/teams/trusted/members", "["+reviewAuthor+","+reviewHuman+"]"),
		githubGet(reviewPath+"/reviews", reviews),
	)

	return githubFixture(t, append(steps, extra...)...)
}

func TestReleaseApprovalRequiresLatestSmoke(t *testing.T) {
	t.Setenv(statusOwnerEnv, "woodpecker")
	statusEnvironment(t)

	const reviews = `[{"user":` + reviewHuman + reviewApprove + `]`

	pull := strings.Replace(reviewOpen(), "feature", "next-release/main", 1)
	status := cycleStatus("sha256:" + githubHash)
	failed := status
	failed.response = strings.Replace(status.response, "success", "failure", 1)
	client := reviewFixture(t, pull, reviews, failed)

	if err := client.Authorize(t.Context(), 15, head, reviewSlug, reviewBot); !errors.Is(err, errPlan) {
		t.Fatalf("approved failed smoke: %v", err)
	}

	client = reviewFixture(t, pull, reviews, status, githubGet(reviewPath, pull))
	if err := client.Authorize(t.Context(), 15, head, reviewSlug, reviewBot); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizeInternal(t *testing.T) {
	t.Parallel()

	const (
		reviews = `[{"user":` + reviewRobot + reviewApprove + `]`
		commits = `[{"author":` + reviewAuthor + `,"committer":` + reviewAuthor + `,"sha":"` + head +
			`","commit":{"verification":{"verified":true}}}]`
		updates = `[{"actor":` + reviewAuthor + `,"ref":"` + reviewBranch + `","activity_type":"push","before":"` +
			later + `","after":"` + head + `"}]`
	)

	client := reviewFixture(t, reviewOpen(), reviews,
		githubGet(reviewPath+"/commits", commits),
		githubGet("/activity", updates),
		githubGet(reviewPath, reviewOpen()),
	)
	if err := client.Authorize(t.Context(), 15, head, reviewSlug, reviewBot); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizeForkByHuman(t *testing.T) {
	t.Parallel()

	const (
		robot = `{"user":` + reviewRobot + reviewApprove
		human = `{"user":` + reviewHuman + reviewApprove
	)

	pull := strings.Replace(reviewOpen(), testRepo, "fork/ci", 1)

	client := reviewFixture(t, pull, "["+robot+"]")
	if err := client.Authorize(t.Context(), 15, head, reviewSlug, reviewBot); !errors.Is(err, errUnverified) {
		t.Fatalf("AI approved a fork: %v", err)
	}

	client = reviewFixture(t, pull, "["+human+"]", githubGet(reviewPath, pull))
	if err := client.Authorize(t.Context(), 15, head, reviewSlug, reviewBot); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizeRejectsHeadMovement(t *testing.T) {
	t.Parallel()

	const reviews = `[{"user":` + reviewHuman + reviewApprove + `]`

	moved := strings.Replace(reviewOpen(), head, merge, 1)
	client := reviewFixture(t, reviewOpen(), reviews, githubGet(reviewPath, moved))

	if err := client.Authorize(t.Context(), 15, head, reviewSlug, reviewBot); !errors.Is(err, errUnverified) {
		t.Fatalf("head changed during authorization: %v", err)
	}
}

func TestReviewSupersession(t *testing.T) {
	t.Parallel()

	members := reviewTeam{1: true, 2: true}
	pull := githubPull{User: reviewer{ID: 1}, Head: githubBranch{SHA: head}}
	human := pullReview{User: reviewer{ID: 2, Type: githubUser}, Commit: head, State: approvedReview}
	bot := pullReview{User: reviewer{ID: 3, Type: githubBot, Login: reviewBot}, Commit: head, State: approvedReview}
	deny, reject, stale, self := human, bot, human, human
	deny.State, reject.State, stale.Commit, self.User.ID = changesReview, changesReview, later, 1

	for _, sample := range []struct {
		reviews           []pullReview
		manual, automatic bool
	}{
		{[]pullReview{stale, self}, false, false},
		{[]pullReview{human, reject}, false, false},
		{[]pullReview{reject, human}, true, false},
		{[]pullReview{reject, bot}, false, true},
		{[]pullReview{deny, bot}, false, false},
		{[]pullReview{deny, reject, bot}, false, false},
		{[]pullReview{deny, human}, true, false},
	} {
		manual, automatic := members.approvals(sample.reviews, pull, reviewBot)
		if manual != sample.manual || automatic != sample.automatic {
			t.Errorf("wrong review decision for %+v", sample.reviews)
		}
	}
}

func TestOnlyCurrentBotDecisionsChangeApproval(t *testing.T) {
	t.Parallel()

	members := reviewTeam{1: true, 2: true}
	pull := githubPull{User: reviewer{ID: 1}, Head: githubBranch{SHA: head}}
	human := pullReview{User: reviewer{ID: 2, Type: githubUser}, Commit: head, State: approvedReview}
	bot := pullReview{User: reviewer{ID: 3, Type: githubBot, Login: reviewBot}, Commit: head, State: approvedReview}
	late, comment, dismissed := bot, bot, bot
	late.Commit, late.State = later, changesReview
	comment.State, dismissed.State = "COMMENTED", dismissedReview

	if ok, _ := members.approvals([]pullReview{human, late}, pull, reviewBot); !ok {
		t.Fatal("late review of a different commit revoked human approval")
	}

	if _, ok := members.approvals([]pullReview{bot, late, comment}, pull, reviewBot); !ok {
		t.Fatal("a stale decision or a comment revoked current bot approval")
	}

	if _, ok := members.approvals([]pullReview{bot, dismissed}, pull, reviewBot); ok {
		t.Fatal("accepted dismissed bot approval")
	}
}

func TestReviewOrigins(t *testing.T) {
	t.Parallel()

	members := reviewTeam{1: true}
	user := reviewer{ID: 1, Type: githubUser}
	pull := githubPull{Commits: 1, Head: githubBranch{SHA: head, Ref: "feature"}}
	commit := reviewCommit{SHA: head, Author: user, Committer: user}

	if members.signed([]reviewCommit{commit}, pull) {
		t.Fatal("unverified signature")
	}

	commit.Commit.Verification.Verified = true
	commit.Author.ID = 2

	if members.signed([]reviewCommit{commit}, pull) {
		t.Fatal("untrusted author")
	}

	update := branchActivity{Actor: user, Kind: "push", Ref: reviewBranch, After: head, Before: later}
	foreign := branchActivity{Actor: reviewer{ID: 2, Type: githubUser}, Kind: "push", Ref: reviewBranch, After: later}

	if members.trustedPushes([]branchActivity{update}, pull) ||
		members.trustedPushes([]branchActivity{update, foreign}, pull) {
		t.Fatal("trusted an incomplete or foreign push history")
	}
}
