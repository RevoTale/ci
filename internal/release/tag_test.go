package release

import (
	"context"
	"errors"
	"testing"
)

const (
	testRepo = "RevoTale/ci"
	testBase = "main"
	head     = "7f4609f474d1eedb09120e3d5793c597041fdf2e"
	merge    = "124999bcca6e2cd1a8f91c0f5902ae9470583890"
	later    = "0b71c19f8de0ef3f3da41cf8b18b927274e45584"
)

type refs struct {
	sha    string
	writes int
}

func (r *refs) Lookup(context.Context, string) (string, error) {
	return r.sha, nil
}

func (r *refs) Create(_ context.Context, _ string, sha string) error {
	r.writes++
	r.sha = sha

	return context.DeadlineExceeded
}

func TestReleaseRetry(t *testing.T) {
	t.Parallel()

	source := Source{Repo: testRepo, Base: testBase, Number: 15, HeadSHA: head,
		Tree: "9173489dd37f4697a6a444c74865eb68f2773393"}
	pull := Merge{Source: source, Merged: true, SHA: merge}
	tags := &refs{}

	for range 2 {
		if err := pull.EnsureTag(t.Context(), tags, source, merge, "v0.1.9"); err != nil {
			t.Fatal(err)
		}
	}

	if tags.sha != merge || tags.writes != 1 {
		t.Fatalf("unexpected tag state: %+v", tags)
	}

	tags.sha = later
	if err := pull.EnsureTag(t.Context(), tags, source, merge, "v0.1.9"); !errors.Is(err, errConflict) {
		t.Fatalf("expected tag conflict, got %v", err)
	}

	if tags.sha != later || tags.writes != 1 {
		t.Fatal("changed an existing tag")
	}
}
