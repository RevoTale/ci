package release

import (
	"context"
	"fmt"
)

// A GitHub Actions installation token cannot trigger the next push workflow.
// In propose mode a maintainer advances only the exact ref in the run summary.
func (g *GitHub) proposeBranch(plan proposal, old, tip string) error {
	branch := "heads/" + g.releaseBranch()
	cmd := "gh api --method POST repos/" + actionsRepo + "/git/refs -f ref=refs/" + branch

	if old != "" {
		cmd = "gh api --method PATCH repos/" + actionsRepo + "/git/refs/" + branch + " -F force=false"
	}

	if old == tip {
		cmd = "Already prepared"
	} else {
		cmd += " -f sha=" + tip
	}

	_, err := fmt.Fprintf(g.proposal, "## Release PR %s\n\nBase `%s` · Previous head `%s` · Target `%s`\n\n"+
		"```\n%s\n```\n\nOpen or refresh the draft from `%s` to `main`.\n",
		plan.tag, plan.base, old, tip, cmd, g.releaseBranch())
	if err != nil {
		return fmt.Errorf("report release branch: %w", err)
	}

	return nil
}

func (g *GitHub) proposeTag(ctx context.Context, pull Merge, source Source, push, tag string) error {
	missing, err := pull.missingTag(ctx, g, source, push, tag)
	if err != nil || !missing {
		return err
	}

	_, err = fmt.Fprintf(g.proposal, "## Verified release PR #%d\n\n```\ngit push origin %s:refs/tags/%s\n```\n",
		source.Number, pull.SHA, tag)
	if err != nil {
		return fmt.Errorf("report approved tag: %w", err)
	}

	return nil
}
