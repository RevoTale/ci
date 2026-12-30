# Release RevoTale/ci

[GitHub Actions](../.github/workflows/ci.yml) runs this public project on GitHub-hosted ARM64 runners. GitHub and GHCR handle publication. No Homelab service is required. Woodpecker projects use [their own workflows and registries](release.md).

## What runs

```text
Ordinary PR         → lint, unit, native images, Woodpecker smoke → ci/ready
Merge to main       → prepare one release PR from all changes since the last tag
next-release/main   → build missing images for ARM64 and AMD64 → show digests
                    → approve smoke → test the pinned images → seal → ci/ready
Release PR merge    → verify the approved tree, manifest and exact merge SHA
vX.Y.Z              → copy by digest → check public pulls → GitHub Release
```

A PR tests GitHub’s merge checkout with read-only permissions. The final `ci/ready` step records the PR number, base commit and tested Git tree. On merge, UCI reuses PR checks only when the run, jobs and trees match. Otherwise it runs each check missing from the protected cache.

Forks must rename a branch called `next-release/main` before opening a PR. A manual **CI** run checks the selected ref. Only protected pushes can prepare candidates. An AI review is optional.

## Run a release

1. Merge the ordinary PR after `ci/ready`. In the **main** job summary, check the base and previous head against the current branches. Run the proposed GitHub CLI command as the publisher. It advances `next-release/main` without force. Open or refresh the draft PR to `main` with the new changelog section.
2. Check the release PR head and both digests in **snapshot**. Approve **uci-smoke** for that run. A fresh runner pulls those digests, signs out and [tests them with Woodpecker](../tests/consumer/smoke.yaml).
3. Check the version and the **Approved manifest** digest in the green `ci/ready` job. Merge the release PR. The [controller](../internal/release/actions.go) checks the workflow, SHA, attempt, digest and completion time at merge.
4. Fetch `origin main`. Confirm the SHA in the **main** job matches the merged PR, then run its tag command. [Publish](../.github/workflows/publish.yml) verifies everything again and publishes the tested bytes. The Git tag points to the merge. The OCI revision stays on the candidate commit.

**Optional automatic refs.** Set `UCI_AUTOMATIC_REFS=true` only with a publisher authorized to update the release branch and create tags. Put its `UCI_FORGE_TOKEN` in `uci-main` only. It needs Actions read, contents and PR write. It performs both ref writes and maintains the draft PR. A missing token stops this mode. The [built-in token cannot trigger the follow-up pushes](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow).

## One-time GitHub setup

- Require PRs, an up-to-date base and `ci/ready` from GitHub Actions on `main`. Require approval of untrusted runs. Reserve release branch writes and `v*` creation for the publisher. Block branch deletion, force-push, tag updates and tag deletion in separate rules without exceptions.
- Restrict **uci-main** to branch `main`, **uci-smoke** to branch `next-release/main` with manual approval, and **uci-publish** to tags `v*`.
- Grant this repository Actions **Write** on GHCR `ci/base` and `ci/buildx`. Allow creation under `ghcr.io/revotale/ci-candidates`. Only trusted maintainers may write workflows. [Package access](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility) applies to a repository.
- Anyone can read this project's candidate images, checks and manifests. Keep secrets out of them. Use the [released images](../README.md#shared-components) in other projects. Woodpecker projects use [private candidate storage](release.md#registry-settings).
- Disable the old publisher. Set the repository variable `UCI_RELEASES=enabled` last. No standing credentials are needed for the default mode.

## Retry

- **Record success failed on main** — check Actions access to `ci-candidates/uci/checks` on HTTP 403. Choose **Re-run failed jobs** on the same push. Confirm **Record success** and **main** pass. Never overwrite a conflicting record.
- **Draft out of date** — use the latest main run. If the push ran before the draft existed, open the draft and rerun the release branch push.
- **Build or smoke failed** — choose **Re-run all jobs** on that push. Verified images skip both Buildx targets. Approve the new attempt after checking the digests.
- **Tag missing** — rerun the main push for the release merge. Use its verified SHA even if main has advanced.
- **Partial publication** — rerun the original tag workflow. If no run exists, dispatch **Publish approved images** on the existing protected tag. Matching digests stay intact. Restore missing approved data before retrying. Never move a tag.

Keep the GHCR candidates for retries. This workflow has no deletion step. The [Woodpecker retention policy](release.md#operator-setup) needs a registry with separate tag permissions.

A changed tree, including `CHANGELOG.md`, invalidates check reuse. Update [the environment](../.uci.json) when external inputs change. Rebuild the controller on Linux ARM64 with the [pinned flags](../.github/actions/bootstrap/action.yml) and review the [checksum](../.github/actions/bootstrap/controller.sha256).
