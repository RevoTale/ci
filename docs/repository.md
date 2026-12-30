# Release RevoTale/ci

Use [GitHub Actions](../.github/workflows/ci.yml) for this repository. For your own Woodpecker project, start with the [consumer guide](release.md).

## What runs

```text
PR into main       → lint, unit, native images, Woodpecker smoke → ci/ready
Merge to main      → update the one release PR since the last tag
next-release/main  → check, stage privately, show both digests
                   → approve smoke, test, seal, retire → ci/ready
Release PR merge   → verify the approved tree and tag the exact merge SHA
vX.Y.Z             → copy by digest, verify pulls, publish GitHub Release
```

A PR tests GitHub's merge checkout without release secrets. A manual run does the same checks on the selected ref. Only a protected push to `next-release/main` can prepare the release candidate. An AI review is optional and independent.

The [smoke test](../tests/consumer/smoke.yaml) runs a small Woodpecker project using our Buildx plugin and base image. It verifies the labels, revision and version of the image the plugin produces. PRs use local tags. Release smoke pulls the two approved digests, signs out and runs on a fresh VM with no publishing credentials.

## Before enabling releases

PR checks work without a private store. Configure the following **before merging the migration**. A protected push fails closed until the last step.

1. Require current PRs and `ci/ready` from GitHub Actions on `main`. Require approval of untrusted changes outside the PR workflow. Limit writes to `next-release/main` and creation of `v*` to the publisher. Block tag updates and deletion. Disable the old publisher before switching.
2. Set the repository variable `UCI_STORE` to a private OCI prefix such as `registry.example/revotale/ci`. Linux ARM64 hosted runners must reach it over trusted HTTPS. Keep candidates private. Exercise two revisions in a test namespace and verify [permissions and cleanup](release.md#operator-setup), including deletion by tag while retaining another tag for the same digest.
3. Set `UCI_CANDIDATE_OWNER` to the GitHub login posting `uci/candidate`. Create the protected environments below. Limit each to the listed refs and put secrets only in those environments. Require manual approval for `uci-smoke`.
4. Verify the read, create, retire and publisher accounts separately. Set the repository variable `UCI_RELEASES` to `enabled` last.

| Environment | Allowed refs | Secrets |
| --- | --- | --- |
| `uci-checks` | `main`, `next-release/main` | Reader and check writer |
| `uci-main` | `main` | Reader and `UCI_FORGE_TOKEN` |
| `uci-candidate` | `next-release/main` | Reader, candidate writer, retirement account and `UCI_STATUS_TOKEN` |
| `uci-smoke` | `next-release/main` | Reader only |
| `uci-publish` | Tags `v*` | Reader, `UCI_FORGE_TOKEN` and GHCR publisher |

Use both `_USERNAME` and `_PASSWORD` with each registry prefix. `UCI_READER` reads. `UCI_STORE` reads and creates immutable records. `UCI_ARCHIVE` can retire a candidate and cannot create one. `UCI_PUBLIC` publishes to `ghcr.io/revotale/ci`. The final pull check uses public access.

`UCI_STATUS_TOKEN` reads contents and PRs and writes commit statuses. Both forge tokens need Actions, PR and status reads. On main the publisher also writes contents and PRs. On tags it writes releases. The main token must [trigger subsequent push workflows](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow). Use a dedicated publisher token for this, since pushes made with the built-in `GITHUB_TOKEN` do not trigger those runs.

## Approve and recover

- **Before smoke**, compare the `snapshot` summary with the current release PR head. Approve only that run and those two digests.
- **Before merge**, check the version, the manifest digest in `uci/candidate` and a green `ci/ready` on the same push. The [controller](../internal/release/actions.go) verifies the run, attempt, SHA, status author and completion time at merge.
- **Candidate failed** — fix the cause and choose **Re-run all jobs** on the protected push. The controller verifies existing records first. A successful image skips both Buildx targets. A failed smoke repeats against the same digests. A seal from another attempt cannot authorize the new run.
- **Tag missing** — retry the main push for the release merge. A later main commit cannot replace its SHA.
- **Partial publication** — rerun the original [tag workflow](../.github/workflows/publish.yml). Matching destinations stay intact. Missing approved bytes or conflicts stop publication. Restore missing data before retrying. Never move a tag.

A changed tree, including `CHANGELOG.md`, invalidates check reuse. Bump [the environment](../.uci.json) if external inputs change. After a controller change, rebuild on Linux ARM64 with the [pinned flags](../.github/actions/bootstrap/action.yml) and review the [checksum](../.github/actions/bootstrap/controller.sha256). Run `task uci:bootstrap` separately for the [Woodpecker example](../examples/woodpecker-release/.woodpecker/) and update every matching hash.
