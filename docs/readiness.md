# UCI readiness

Use this checklist after [operator setup](release.md#operator-setup). Keep the current publisher until the checks below are in place. Never run two publishers for the same release.

## Before merging the UCI workflows

| Where | Required result |
| --- | --- |
| GitHub | Require PRs into `main` and an up-to-date base. Only the release bot can update `next-release/main`. Only the publisher can create stable tags. Nobody can move or delete them. |
| Review | A trusted check outside the PR checkout runs the approved `uci authorize`. An unchecked PR cannot merge or start a privileged build. A new commit invalidates approval. |
| Woodpecker | Use an isolated builder. Keep repository trust off. Hold untrusted runs and the release branch push until approved. Disable cancellation of previous **push** pipelines so a later merge cannot interrupt tagging. Cancellation for ordinary PRs is optional. |
| Private OCI | Set `UCI_REGISTRY` before YAML evaluation. Verify the staging account can write and the reader can pull. Neither PR code nor Buildx receives those credentials. Candidate tags must be immutable. |
| GitHub identities | Set `UCI_CANDIDATE_OWNER` and `UCI_WOODPECKER_OWNER` to the two [status creators](release.md#candidate-approval) in the environment of `uci authorize`, `uci main` and `uci publish`. Leave `UCI_STATUS_OWNER` unset unless PR reuse is trusted. |

For RevoTale/ci, check [main](https://api.github.com/repos/RevoTale/ci/branches/main), [the release branch](https://api.github.com/repos/RevoTale/ci/branches/next-release%2Fmain), [rulesets](https://api.github.com/repos/RevoTale/ci/rulesets) and [Woodpecker settings](https://ci.revotale.com/api/repos/4). Verify the actual rules and bypass lists as an administrator.

In [Woodpecker settings](https://woodpecker-ci.org/docs/usage/project-settings), `forks` alone lets internal pushes run immediately. Use approval for all events without a bot exemption to hold the candidate push, or enforce the same restriction externally. Approval holds a whole pipeline. The server must enforce privileged execution independently of the YAML.

## Test the review check

Run a trusted, pinned controller outside the PR workspace. During [bootstrap](release.md#first-release) use a reviewed build with the approved checksum. Give it read-only GitHub access.

- Supply `CI_PIPELINE_EVENT=pull_request`, `CI_REPO`, `CI_REPO_DEFAULT_BRANCH`, `CI_COMMIT_PULL_REQUEST` and the current PR head in `CI_COMMIT_SHA`.
- Set `CI_SYSTEM_URL`, `CI_REPO_ID`, both status creators, `UCI_TEAM`, `UCI_REVIEW_BOT` and `UCI_REVIEW_TOKEN` as described in [operator setup](release.md#operator-setup).
- Before an ordinary privileged build, require successful validation and `uci authorize`. Before merge, repeat authorization and require all ordinary PR jobs. For a release PR, authorize the [candidate builder](release.md#approve-the-candidate-builder) separately. Run `uci authorize` for that PR only after the candidate finishes.

Try a PR without approval, a team-approved revision and a later commit. Expect blocked, allowed, then blocked. Require a fresh human approval for external changes. The repository supplies the command. The operator must connect its exit status to the builder and merge controls.

## Before merging a release PR

1. Wait for the protected push to update the release PR. A pre-existing PR may already be marked ready. Ignore checks on its old head.
2. Compare the latest protected push for that head in [Woodpecker](https://ci.revotale.com/repos/4) with both [GitHub statuses](release.md#candidate-approval). Require the same workflow URL, successful smoke for images and a manifest digest. Hold the merge if a newer run is blocked, missing or unsuccessful.
3. In a test repository, restart a successful candidate and interrupt smoke. The previous green result must no longer allow merge. Restore access and retry. The candidate digest must stay the same.

## After publication

Check the Git tag against the release PR merge SHA. Pull each release tag as a consumer and compare its index digest with the approved manifest. Verify attached files by SHA-256. Replaying the original tag pipeline must preserve every digest and skip matching uploads. See [recovery](release.md#retry).
