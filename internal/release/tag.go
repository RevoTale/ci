// Package release binds release tags to verified GitHub merges.
package release

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const keySHA = "sha"

var (
	errUnverified = errors.New("release PR does not match the approved candidate")
	errConflict   = errors.New("release tag does not point to the approved merge")
)

// Source identifies the reviewed PR revision and the tree tested for merge.
type Source struct {
	Repo    string `json:"repo"`
	Base    string `json:"base"`
	HeadSHA string `json:"headSha"`
	Tree    string `json:"tree"`
	Number  int    `json:"number"`
}

// Tags only permits reading and creating refs. A missing ref returns "", nil.
type Tags interface {
	Lookup(ctx context.Context, tag string) (string, error)
	Create(ctx context.Context, tag, sha string) error
}

// Merge is populated from GitHub after the PR has merged.
type Merge struct {
	MergedAt time.Time
	SHA      string
	Source   Source
	Merged   bool
}

// EnsureTag uses the trusted candidate and the original push, even on retry.
func (m Merge) EnsureTag(ctx context.Context, tags Tags, approved Source, push, tag string) error {
	missing, err := m.missingTag(ctx, tags, approved, push, tag)
	if err != nil || !missing {
		return err
	}

	// A timeout or a racing creator can leave the correct ref in place.
	createErr := tags.Create(ctx, tag, m.SHA)

	missing, err = m.missingTag(ctx, tags, approved, push, tag)
	if err != nil || missing {
		return fmt.Errorf("verify tag %s: %w", tag, errors.Join(errConflict, createErr, err))
	}

	return nil
}

func (m Merge) missingTag(ctx context.Context, tags Tags, approved Source, push, tag string) (bool, error) {
	if !ValidTag(tag) {
		return false, errInput
	}

	if !m.matches(approved, push) {
		return false, errUnverified
	}

	current, err := tags.Lookup(ctx, tag)
	if err != nil {
		return false, fmt.Errorf("read tag %s: %w", tag, err)
	}

	if current != "" && current != m.SHA {
		return false, fmt.Errorf("%w: %s resolves to %s, expected %s", errConflict, tag, current, m.SHA)
	}

	return current == "", nil
}

func (m Merge) matches(approved Source, push string) bool {
	return m.Merged && m.Source == approved && m.SHA == push && m.valid()
}

func (m Merge) valid() bool {
	return m.Source.Number > 0 && m.Source.Repo != "" && m.Source.Base != "" &&
		commitSHA(m.Source.HeadSHA) && commitSHA(m.Source.Tree) && commitSHA(m.SHA)
}
