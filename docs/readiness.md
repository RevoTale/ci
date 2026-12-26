# UCI readiness

Use this checklist after [operator setup](release.md#operator-setup). Keep the current publisher until the checks below are in place. Never run two publishers for the same release.

## Before merging the UCI workflows

| Where | Required result |
| --- | --- |
| GitHub | Require PRs into `main` and an up-to-date base. Only the release bot can update `next-release/main`. Only the publisher can create stable tags. Nobody can move or delete them. |
| Optional AI review | The repository runs its own review workflow. GitHub blocks a failed review only when its status is required. |
| Woodpecker | Use an isolated builder. Keep repository trust off. Hold untrusted runs and the release branch push until approved. Disable cancellation of previous **push** pipelines so a later merge cannot interrupt tagging. Cancellation for ordinary PRs is optional. |
| Private OCI | Set `UCI_REGISTRY` before YAML evaluation. Verify the staging account can write and the reader can pull. Neither PR code nor Buildx receives those credentials. Candidate tags must be immutable. |
| GitHub identities | Set `UCI_CANDIDATE_OWNER` and `UCI_WOODPECKER_OWNER` to the two [status creators](release.md#candidate-approval) for `uci main` and `uci publish`. Leave `UCI_STATUS_OWNER` unset unless PR reuse is trusted. |

For RevoTale/ci, check [main](https://api.github.com/repos/RevoTale/ci/branches/main), [the release branch](https://api.github.com/repos/RevoTale/ci/branches/next-release%2Fmain), [rulesets](https://api.github.com/repos/RevoTale/ci/rulesets) and [Woodpecker settings](https://ci.revotale.com/api/repos/4). Verify the actual rules and bypass lists as an administrator.

In [Woodpecker settings](https://woodpecker-ci.org/docs/usage/project-settings), `forks` alone lets internal pushes run immediately. Use approval for all events without a bot exemption to hold the candidate push, or enforce the same restriction externally. Approval holds a whole pipeline. The server must enforce privileged execution independently of the YAML.

## Before merging an ordinary PR

1. Confirm Woodpecker holds the run before any privileged step. Check the source, SHA and workflow before approving it. A new commit must be held again.
2. Verify that validation and both image jobs pass for the current revision. An AI review, if enabled, runs independently. Check GitHub's required statuses before merging.

## Before merging a release PR

1. Wait for the protected push to update the release PR. A pre-existing PR may already be marked ready. Ignore checks on its old head.
2. Compare the latest protected push for that head in [Woodpecker](https://ci.revotale.com/repos/4) with both [GitHub statuses](release.md#candidate-approval). Require the same workflow URL, successful smoke for images and a manifest digest. Hold the merge if a newer run is blocked, missing or unsuccessful.
3. In a test repository, restart a successful candidate and interrupt smoke. The previous green result must no longer allow merge. Restore access and retry. The candidate digest must stay the same.

## After publication

Check the Git tag against the release PR merge SHA. Pull each release tag as a consumer and compare its index digest with the approved manifest. Verify attached files by SHA-256. Replaying the original tag pipeline must preserve every digest and skip matching uploads. See [recovery](release.md#retry).
