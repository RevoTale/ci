# Woodpecker release readiness

This checklist applies to Woodpecker consumers. See [GitHub Actions](repository.md) for RevoTale/ci itself.

Use this checklist after [operator setup](release.md#operator-setup). Keep the current publisher until the checks below are in place. Never run two publishers for the same release.

## Before merging the UCI workflows

| Where | Required result |
| --- | --- |
| GitHub | Require PRs into `main`, an up-to-date base and [`ci/ready`](#required-merge-check). Only the release bot can update `next-release/main`. Only the publisher can create stable tags. Nobody can move or delete them. |
| Optional AI review | The repository runs its own review workflow. GitHub blocks a failed review only when its status is required. |
| Woodpecker | Use an isolated builder. Keep repository trust off. Hold untrusted runs and the release branch push until approved. Disable cancellation of previous **push** pipelines so a later merge cannot interrupt tagging. Cancellation for ordinary PRs is optional. |
| Private OCI | Check the [registry settings](release.md#registry-settings) and confirm each repository has its own path. With disposable tags, check that staging can create but cannot overwrite or delete. The archive account can move a candidate to `obsolete-*` but cannot create a candidate or delete by digest. The reader can only pull. Keep these credentials out of PRs and Buildx. |
| GitHub identities | Set `UCI_CANDIDATE_OWNER` and `UCI_WOODPECKER_OWNER` to the two [status creators](release.md#candidate-approval) for `uci main` and `uci publish`. Leave `UCI_STATUS_OWNER` unset unless PR reuse is trusted. |

Check both branch rules, tag rules and all bypass lists as an administrator in the consumer repository.

In [Woodpecker settings](https://woodpecker-ci.org/docs/usage/project-settings), `forks` alone lets internal pushes run immediately. Use approval for all events without a bot exemption to hold the candidate push, or enforce the same restriction externally. Approval holds a whole pipeline. The server must enforce privileged execution independently of the YAML.

## Required merge check

Woodpecker consumers can use the same GitHub check on both kinds of PR. Use the two filenames below only for final workflows without a matrix. The server matches names and events. Each repository controls the branch filters and required work.

| Event | What must pass before `ci/ready` |
| --- | --- |
| Ordinary PR | Validation and both native image jobs → [uci-pr-ready.yaml](../examples/woodpecker-release/.woodpecker/uci-pr-ready.yaml) |
| Protected push to `next-release/main` | Both staged images, consumer smoke, seal and retirement → [uci-release-ready.yaml](../examples/woodpecker-release/.woodpecker/uci-release-ready.yaml) |

The final workflows have no checkout, secrets or tests. A manual run cannot satisfy the check. Adapt each `depends_on` to the project's last required workflow. For a binary-only project, for example, wait for the tested binaries on PRs and the complete candidate workflow on release pushes. Keep both dependencies mandatory.

**Once per server.** Set this [option](https://woodpecker-ci.org/docs/administration/configuration/server#status_context_format) under the Woodpecker server's Compose `environment` and recreate the server. This example matches the `RevoTale` owner. Scope it to the organization you manage. Other workflow names, numbered matrix jobs and organizations keep their default status names.

```yaml
WOODPECKER_STATUS_CONTEXT_FORMAT: >-
  {{if and (eq .owner "RevoTale") (eq .axis_id 0)
  (or (and (eq .event "pr") (eq .workflow "uci-pr-ready"))
  (and (eq .event "push") (eq .workflow "uci-release-ready")))}}ci/ready{{else}}{{ .context }}/{{ .event }}/{{ .workflow }}{{if not (eq .axis_id 0)}}/{{.axis_id}}{{end}}{{end}}
```

**Once per repository.** Verify both paths before requiring `ci/ready` on the default branch. While a run awaits approval, GitHub should show the check as pending. If you see `ci/woodpecker/pr/uci-pr-ready` or `ci/woodpecker/push/uci-release-ready`, check the server setting and retry the original event. Keep the [two candidate statuses](release.md#candidate-approval) unchanged.

## Before merging an ordinary PR

1. Confirm Woodpecker holds the run before any privileged step. Check the source, SHA and workflow before approving it. A new commit must be held again.
2. Verify that `ci/ready` follows both image jobs on the current revision. An AI review, if enabled, runs independently.

## Before merging a release PR

1. Wait for the protected push to update the release PR. A pre-existing PR may already be marked ready. Ignore checks on its old head.
2. Wait for `ci/ready`. Compare the latest protected push for that head in Woodpecker with both [candidate statuses](release.md#candidate-approval). Require the same candidate workflow URL, successful smoke for images and a manifest digest. Hold the merge if a newer run is blocked, missing or unsuccessful.
3. In a test repository, restart a successful candidate and interrupt smoke. The previous green result must no longer allow merge. Restore access and retry. The candidate digest must stay the same.

## After publication

Check the Git tag against the release PR merge SHA. Pull each release tag as a consumer and compare its digest with the approved manifest. Verify attached files by SHA-256. Replaying the original tag pipeline must preserve every digest and skip matching uploads. See [recovery](release.md#retry).
