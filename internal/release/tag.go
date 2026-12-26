// Package release binds release tags to verified GitHub merges.
package release

import (
	"context"
	"errors"
	"fmt"
	"regexp"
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
	if !ValidTag(tag) {
		return errInput
	}

	if !m.matches(approved, push) {
		return errUnverified
	}

	current, err := tags.Lookup(ctx, tag)
	if err != nil {
		return fmt.Errorf("read tag %s: %w", tag, err)
	}

	if current == "" {
		// A timeout or a racing creator can leave the correct ref in place.
		createErr := tags.Create(ctx, tag, m.SHA)

		current, err = tags.Lookup(ctx, tag)
		if err != nil || current == "" {
			return fmt.Errorf("verify tag %s: %w", tag, errors.Join(errConflict, createErr, err))
		}
	}

	if current != m.SHA {
		return fmt.Errorf("%w: %s resolves to %s, expected %s", errConflict, tag, current, m.SHA)
	}

	return nil
}

func (m Merge) matches(approved Source, push string) bool {
	return m.Merged && m.Source == approved && m.SHA == push && m.valid()
}

func (m Merge) valid() bool {
	sha := regexp.MustCompile(`^[0-9a-f]{40}$`)

	return m.Source.Number > 0 && m.Source.Repo != "" && m.Source.Base != "" &&
		sha.MatchString(m.Source.HeadSHA) && sha.MatchString(m.Source.Tree) && sha.MatchString(m.SHA)
}
