# Woodpecker releases with UCI

Use this guide to release your project. [GitHub Actions builds and publishes RevoTale/ci itself](repository.md).

## Consumer setup

For checks alone, pick [Docker](../examples/woodpecker.yaml) or [files](../examples/task-workflow.yaml). The [full release example](../examples/woodpecker-release/.woodpecker/) ships a base image and a privileged Buildx plugin.

1. **Copy the eight YAML files** into `.woodpecker/` or adapt existing jobs in place. Preserve the triggers and [two final workflows](readiness.md#required-merge-check).
2. **Pin a verified release** with `uci` in the base and, for Docker, `uci_image` support in the wrapper. The example [bootstraps](#first-release) because v0.1.8 lacks UCI. Remove `bootstrap`, `verify-bootstrap` and the `install-uci` anchors and calls. In `candidate-pending`, replace `depends_on: [verify-bootstrap]` with `depends_on: []`. Replace `/tmp/uci` with `/usr/local/bin/uci`.
3. **Configure [`.uci.json`](../.uci.json).** Set [images and platforms](#image-platforms), [files](#files) and a distinct `environment` for your Woodpecker runner and toolchain. Use your own runner labels and [registry settings](#registry-settings).
4. **Adapt checks.** In `validate.yaml`, lint `.woodpecker/` and replace the example fixtures with your project checks. Keep lint and unit tests. Set the image matrix, Dockerfiles and [required labels](../README.md#required-docker-settings). In `candidate.yaml`, replace the two consumer steps with a smoke test of your staged images before sealing.
5. **Verify before switching.** Complete [operator setup](#operator-setup) and [readiness checks](readiness.md). Disable the previous publisher before enabling release writes.

## Registry settings

For checks alone, skip this section. For releases, set these non-secret values before [Woodpecker evaluates the YAML](https://woodpecker-ci.org/docs/usage/environment). Use the server’s `WOODPECKER_ENVIRONMENT` for shared defaults. Keep [credentials](#operator-setup) in Woodpecker secrets.

| Variable | Required | Example |
| --- | --- | --- |
| `UCI_REGISTRY` | Yes, private OCI storage | `cache.example:5443/staging` |
| `UCI_PUBLIC_REGISTRY` | Optional for images, defaults to `ghcr.io` | `images.example/releases` |

Supply a host with an optional port and path. Omit the scheme and trailing slash. The example appends the lowercase repository name using `${CI_REPO,,}`. For `RevoTale/Ship-It` the defaults give these paths.

```text
UCI_STORE   cache.example:5443/staging/revotale/ship-it
UCI_PUBLIC  ghcr.io/revotale/ship-it
```

If your destination uses a different namespace, set the full `UCI_PUBLIC` in [release.yaml](../examples/woodpecker-release/.woodpecker/release.yaml). Keep the two prefixes separate. Use the same `UCI_STORE` for every protected step in one project.

## Flow

[See the diagram](../README.md#optional-docker-releases-with-uci). For ordinary PRs, check the exact revision and workflow before admitting the run in Woodpecker.

| Event | Workflows | Result |
| --- | --- | --- |
| Ordinary PR or manual run | [validate](../examples/woodpecker-release/.woodpecker/validate.yaml), [image](../examples/woodpecker-release/.woodpecker/image.yaml), [uci-pr-ready](../examples/woodpecker-release/.woodpecker/uci-pr-ready.yaml) on PRs only | Lint, unit, native artifact tests and builds. No publication credentials. |
| Ordinary merge to main | validate, [checks](../examples/woodpecker-release/.woodpecker/checks.yaml), [release-pr](../examples/woodpecker-release/.woodpecker/release-pr.yaml) | Update the cumulative release PR. Only the latest main run can refresh it. |
| Protected push to `next-release/main` | validate, checks, image, [candidate](../examples/woodpecker-release/.woodpecker/candidate.yaml), [uci-release-ready](../examples/woodpecker-release/.woodpecker/uci-release-ready.yaml) | Stage the selected platforms privately, run consumer smoke, seal the manifest and retire earlier candidates. |
| Release PR merge | validate, checks, release-pr | Verify the approved tree, statuses at merge and availability of all source content. Tag the exact GitHub `merge_commit_sha`. |
| Stable tag `vX.Y.Z` | [release](../examples/woodpecker-release/.woodpecker/release.yaml) | Copy images by digest. Verify the selected platforms as a consumer and files by SHA-256. Publish GitHub Release last. |

**Version.** A new project starts at `v0.1.0`. A previous `v0.0.x` also advances to `v0.1.0`. After that, the highest change since the last release wins.

| PR label | Next version from `v0.1.9` |
| --- | --- |
| `breaking` | `v1.0.0` |
| `feature`, `feature 🚀️`, `enhancement`, `refactor`, `enhancement 👆️` | `v0.2.0` |
| Any other label or none | `v0.1.10` |

UCI updates one release PR with all changes since the last release and writes the version to `CHANGELOG.md`. A new PR starts as a draft. An existing PR keeps its draft state.

**Candidate.** Buildx exports a local OCI layout without credentials. `uci stage` stores it as `candidate-<head-sha>`. In this example, [approve the candidate builder](#approve-the-candidate-builder) for each new head. Smoke builds a small consumer with the staged wrapper and base, checking OCI labels and provenance. UCI compares digests before and after smoke.

**Approval.** `uci seal` checks the protected lint, unit and build records. It stores the repository, PR number, head, tree, version, environment, checks and artifacts in `uci/manifests`. The `uci/candidate` status shows the digest. Published images retain the tested candidate revision even if main has advanced.

**Retirement.** After `seal`, `uci retire` rechecks the open PR and its sealed manifest with a separate account. It moves earlier sealed revisions of this PR to `obsolete-<sha>`, even across failed revisions. It moves each manifest last so a retry can finish the work.

UCI replaces [ready-release-go](https://github.com/woodpecker-ci/plugin-ready-release-go/blob/4.2.0/src/cmd/release.ts) so it can tag the exact release PR merge.

## Reuse

[Protected checks](../examples/woodpecker-release/.woodpecker/checks.yaml) store lint and unit successes independently in `uci/checks`. Keys include the repository, operation, Git tree, declared environment and actual OS/architecture. The tree covers the Taskfile, dependencies, source and workflow configuration. Bump the environment in [the settings](../.uci.json) when external inputs change. Keep metadata-dependent checks out of this cache unless their inputs are included.

Each protected job reads its matching record first. A hit skips the task and the GitHub PR lookup. PRs cannot write records. Set `UCI_STATUS_OWNER` only for an enforced, pinned PR validation workflow and identical runner environment. Then main can reuse the latest Woodpecker validation success for a same-repository PR with a matching tree, trusted creator and pipeline URL. If neither source confirms success, run the check. A changed changelog changes the tree. Format and workflow checks still run on protected pushes.

### Candidate approval

GitHub requires [`ci/ready`](readiness.md#required-merge-check) for merge. UCI verifies two separate statuses on the current release PR head. Both must link to the same successful candidate workflow in the latest protected push.

| GitHub status | Who sets it | What to check |
| --- | --- | --- |
| `uci/candidate` | UCI | The description contains the approved manifest digest. |
| `ci/woodpecker/push/candidate` | Woodpecker | The whole workflow passed, including smoke for images and `uci retire`. |

Keep the workflow named `candidate.yaml`. Run `uci pending` during protected validation and `uci failure` if the candidate workflow fails. Sealing posts the digest before retirement. A failed retirement still blocks `ci/ready`. An earlier failure or cancellation can leave UCI pending.

Before merge, check the version and compare the [live run with GitHub](readiness.md#before-merging-a-release-pr). Verify both statuses for the current head. Mark the draft ready and merge when GitHub allows it. After merge, UCI checks the [GitHub statuses](https://docs.github.com/en/rest/commits/statuses) as of `merged_at`. A later restart cannot approve a missing result or invalidate an approved release.

### Candidate retries

`uci preflight NAME` runs after the image's concurrency lock. A read-only step checks the open release PR, head, tree, environment, build and release platforms, version, image name and digest. The wrapper reads its decision for this image and attempt from `.uci/build.json`. Pull requests and manual runs always build.

- On a miss the builder tests the runtime and exports the release image. After both steps pass, `uci stage` validates the local layout and stores the success record in `uci/checks` before creating the private candidate tag. A lost response after the upload is safe to retry.
- On a hit the pinned RevoTale wrapper checks mandatory metadata and skips the two Buildx actions. The plugin steps still start. Staging rechecks the protected record and digest. Smoke runs against the staged images.
- A registry error, missing proof, changed digest or missing sealed image stops the pipeline. Keep records for the lifetime of the corresponding candidate. An interrupted build with no staged tag can run again.

| Retry after switching both pins | Product Buildx calls | Smoke fixture builds |
| --- | ---: | ---: |
| One of two images staged | 2 | 1 |
| Smoke failed after both images staged | 0 | 1 |
| Publication failed | 0 | 0 |

### First release

The [Woodpecker example](../examples/woodpecker-release/.woodpecker/) uses this repository’s source and the verified v0.1.8 images. That wrapper enforces the four required labels but can repeat Buildx on a candidate restart. Staging keeps the original verified digest. With a released UCI base, start at step 3.

1. A credential-free step runs `task uci:bootstrap` on Linux ARM64. It builds the controller with Go 1.27.5 and prints its SHA-256. The pinned v0.1.8 base downloads this toolchain through the Go module proxy. Keep checksum verification enabled.
2. Each protected step copies the controller to its own `/tmp/uci`. The checksum in the reviewed workflow must match before it runs. If the controller changes, rebuild from a clean checkout and update every `install-uci` anchor in the same PR. Never copy a checksum from an untrusted run.
3. After a successful release, allowlist the verified Buildx tag and index digest. Pin both new images in all workflows. Replace bootstrap and checksum commands with direct calls to `/usr/local/bin/uci` from the pinned base. Keep `uci_image` on both candidate targets and update [the environment](../.uci.json).
4. Let the first candidate with the new pins pass, then restart that same protected push. Both product steps should log `Reusing verified candidate` with their original digests. Only the smoke fixture should invoke Buildx.

### Approve the candidate builder

This extra approval applies when shipping the privileged Buildx plugin itself. An ordinary application uses the already approved, digest-pinned plugin.

1. Hold the protected `next-release/main` push for approval. Check the bot branch, exact head SHA and workflow. Ensure only the staging service can create the immutable candidate tag.
2. On the Woodpecker server, allow the exact private reference `<UCI_REGISTRY>/<owner>/<repo>/buildx:candidate-<full-head-SHA>` in `WOODPECKER_PLUGINS_PRIVILEGED`. Apply the server configuration. Keep execution on the isolated builder. Never allow the whole repository without a tag.
3. [Approve the blocked push](https://github.com/woodpecker-ci/woodpecker/blob/v3.21.0/server/pipeline/approve.go#L38-L54). If the original run already failed at smoke, verify the staged digest, then [restart that push](https://github.com/woodpecker-ci/woodpecker/blob/v3.21.0/server/pipeline/restart.go#L39-L96). A new manual event cannot seal a candidate.
4. Verify `uci/candidate` for this revision. Remove the temporary entry when the run finishes. Repeat for a new SHA or a smoke retry.

## Operator setup

Complete these steps **before enabling release writes**. The repository cannot grant or restrict server permissions. Use [the readiness checklist](readiness.md) to verify them.

- Use Woodpecker 3.21 with a separate builder host. Keep host volumes and repository-wide privilege disabled. Restrict privileged plugin execution independently of PR YAML. Allow only the exact pinned wrapper in your [image workflow](../examples/woodpecker-release/.woodpecker/image.yaml). Only projects shipping that plugin need [candidate builder approval](#approve-the-candidate-builder). Give the agent pull-only access to private images. Never give pull credentials to PR commands.
- In Woodpecker, hold untrusted runs for a trusted team member to check the exact SHA and workflow. Repeat for new commits. Approval admits the whole pipeline. Let validation pass before Docker runs.
- In GitHub, require PRs into main and checks against the current base. Reserve `next-release/main` for the project’s release writer. Reject forks using that name. Only the publisher can create stable tags. Deny moving or deleting them.
- **Optional review.** Configure a separate reviewer workflow in the repository. GitHub can require its status. The reviewer owns any override and must report success before a required check clears. A successful review grants no builder privileges.
- Set `UCI_CANDIDATE_OWNER` to the GitHub login posting `uci/candidate` and `UCI_WOODPECKER_OWNER` to the login posting Woodpecker statuses. Supply both non-secret logins to `uci main` and `uci publish`. Configure [`ci/ready`](readiness.md#required-merge-check) for the consumer repository. Keep the default names for validation and candidate statuses. Only `UCI_STATUS_OWNER` opts into PR reuse. Wait for the new candidate before merging a legacy release PR.
- Set the [registry prefixes](#registry-settings). Both require credentials and TLS. Use one writer per namespace, deny overwrites and prevent removal of published tags.
- Protect [secrets](https://woodpecker-ci.org/docs/usage/security-boundaries) by event **and** trusted ref and configuration. Event-only restrictions allow other pushes to request the same secrets in their own YAML. Restrict pushers or enforce this at the server. Never approve arbitrary workflows with these credentials.

| Secret | Where used |
| --- | --- |
| `uci_read_token` | Protected pushes, read PRs, commits and statuses |
| `uci_store_username`, `uci_store_password` | Read and create check records and candidates on protected pushes. No update or delete. |
| `uci_archive_username`, `uci_archive_password` | `retire` only on the protected release branch. Read artifacts, create `obsolete-*` and remove `candidate-*` by tag. No candidate creation, overwrite, digest deletion or check access. |
| `uci_reader_username`, `uci_reader_password` | Read private records and artifacts during preflight, smoke, main and tag verification |
| `uci_status_token` | Protected candidate push only, read PRs and contents, write commit statuses as `UCI_CANDIDATE_OWNER` |
| `forge_token` | Main and protected tags, contents and PR writes plus status reads |
| `registry_username`, `registry_password` | Publish images to the destination on protected tags only |

Publication always requires credentials. For public images, verification uses anonymous pulls. For private releases only, pass a separate read-only account in `UCI_CONSUMER_USERNAME` and `UCI_CONSUMER_PASSWORD` to the publish step. Never reuse the publisher token.

Use a registry supporting OCI 1.1 artifacts, separate tag permissions and tag-only deletion. The registry cannot tell which PR is current. Only the trusted `retire` step may use the archive account. Configure automatic cleanup of `obsolete-*` after seven days by default. Preserve active, published and retry inputs. Review incomplete uploads separately.

## Retry

| Failure | Recovery |
| --- | --- |
| PR creation after branch push | Restart the current main pipeline, then the protected release branch push if it timed out waiting for the PR. |
| A new main push ran while the previous tag was missing | Restart the original release merge first. After its tag exists, restart the newest main push. |
| Release PR closed without merging | Reopen that PR or prepare a fresh revision. Another PR cannot inherit the sealed manifest. |
| Smoke or staging | Fix permissions or infrastructure and retry the candidate push. A changed source requires a new candidate. |
| Retirement | Fix archive permissions or availability. Restart the same protected push. Already moved tags stay in place. |
| Tag creation or lost GitHub response | Retry the original merge pipeline. An identical tag is accepted. A different SHA stops the run. |
| Git tag exists but no tag pipeline started | Verify the merge SHA. [Redeliver the original GitHub push webhook](https://docs.github.com/en/webhooks/testing-and-troubleshooting-webhooks/redelivering-webhooks) for that tag within three days. If a pipeline exists, restart it instead. Never recreate the tag. |
| Consumer cannot pull the tag | Fix package visibility or the reader account. Restart the tag pipeline. The same digest is verified again. |
| Partial image copy or asset upload | Retry the tag pipeline. Matching artifacts stay untouched. Only a known empty GitHub `starter` on the matching draft can be removed and reuploaded. A late retry preserves a newer stable release as Latest. |
| Unexpected digest, foreign status, inconsistent draft or missing manifest | Stop and investigate. Restore the approved bytes or prepare a new version. Never move a published tag. |

Before copying images, UCI checks existing GitHub release notes and assets for conflicts. It checks again before finishing the release. Publication across packages is not atomic. After a retry, compare the release PR's status digest with the stored manifest, verify each public image digest and confirm the Git tag still resolves to the recorded merge. See [local checks](local-verification.md).

## Image platforms

Omit `imagePlatform` in [`.uci.json`](../.uci.json) to release **both** Linux ARM64 and AMD64. To build one platform for every image, use `linux/amd64` or `linux/arm64`. For example, an AMD64-only service can use

```json
{"environment":"pinned-toolchain-and-runner-v1","images":["app"],"imagePlatform":"linux/amd64","files":[]}
```

Use the same runner platform for `checks`, `image` and `candidate`. UCI includes the runner architecture in the results it verifies at seal time. For AMD64-only images, choose an AMD64 runner for all three jobs and update `environment`.

1. In each [image job](../examples/woodpecker-release/.woodpecker/image.yaml), run `uci preflight NAME`. It writes the version and selected platforms to `.uci/version.env`.
2. Set `uci_image: NAME` on both Buildx steps. Run `artifact-test` natively. Only the `release` export reads `env_file: .uci/version.env`. Omit `settings.platforms` there. Run `uci stage NAME` on the exported `.uci/layout`.
3. In a fresh [candidate job](../examples/woodpecker-release/.woodpecker/candidate.yaml), run `uci snapshot`, use the staged images in a consumer smoke test, then run `uci seal` and `uci retire` in separate steps.

UCI verifies the exact platform set and required labels before sealing and again through the consumer registry. Publication preserves the digest of the index or single manifest.

## Files

For a file-only project, use settings such as

```json
{"environment":"pinned-toolchain-and-runner-v1","images":[],"files":["dist/app-linux-arm64","dist/app-linux-amd64"]}
```

On the protected release branch push, run [validate](../examples/woodpecker-release/.woodpecker/validate.yaml) and [checks](../examples/woodpecker-release/.woodpecker/checks.yaml) first. Set `depends_on: [validate, checks]` on the file candidate workflow. Missing or mismatched lint or unit records block `uci seal`.

Run these four steps in a fresh workspace on the same platform as the checks. Keep the controller in the pinned base image.

| Step | Access | What it does |
| --- | --- | --- |
| `uci restore` | Read PR and private registry | Verify the whole file set and restore matching bytes to `.uci/assets/`. |
| `uci files` | No secrets | On a miss run `task build` then `task test:artifact` with only PATH and HOME. Record the tested hashes. |
| `uci seal` | Read PR, write private registry and status | Recheck the hashes, store files, then record the manifest digest on the PR. |
| `uci retire` | Read PR, archive account | Retire older sealed revisions of this PR. |

Use distinct filenames even after lowercasing. A missing file before sealing repeats the single build task for the set. Changed hashes or a missing sealed file stop the release. File-only projects omit Docker jobs and public registry credentials.

For mixed releases, run `restore` and `files` in the smoke workspace before `seal`. Run `retire` once for the combined manifest.

## Historical verification

[Release v0.1.8](https://github.com/RevoTale/ci/releases/tag/v0.1.8) supplied the example pins for ARM64 and AMD64. [Tag pipeline #79](https://ci.revotale.com/repos/4/pipeline/79) published both images. Smoke failed because the server had not allowed the new wrapper. After updating the allowlist, [server smoke #87](https://ci.revotale.com/repos/4/pipeline/87) passed without rebuilding the release.

Those runs predate UCI. Use [local checks](local-verification.md) and [server readiness](readiness.md) to verify your own setup.
