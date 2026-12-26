# Releases

## Release checklist

| When | Who | What to do |
| --- | --- | --- |
| Once per repository | Operator | Complete [operator setup](#operator-setup) and [check readiness](readiness.md) before enabling release writes. |
| Ordinary PR | Reviewer | Review the current commit. Require checks and approval for the isolated Docker build. |
| After merge | UCI | Update the single release PR with all changes since the last version. |
| New release PR revision | Operator | For this repository, [authorize that candidate](#approve-the-candidate-builder) for smoke. |
| Ready to ship | Maintainer | Check the version. For a bot-authored PR, get a team member’s approval on the current head. Confirm both [candidate statuses](#candidate-approval) for the current head. Mark the draft ready and merge. |
| After merge | UCI | Tag that merge SHA, copy approved artifacts, verify and publish the GitHub release. |
| Interrupted | Maintainer | [Restart the original event](#retry). Do not move the tag. |

## Flow

```mermaid
flowchart TD
    PR["Ordinary PR"] --> V["Validate on the current base"]
    V --> G{"Trusted builder approval"}
    G -->|Denied| Stop["Block merge"]
    G -->|Approved| B["Native artifact-test and build"]
    B --> M["Merge to main"]
    M --> R["Update next-release/main with all changes since the last tag"]
    R --> C["Protected push builds a private ARM64 + AMD64 candidate"]
    C --> S["Smoke test and record immutable OCI manifest"]
    S --> A["Review uci/candidate and merge the release PR"]
    A --> T["Tag the actual merge SHA"]
    T --> P["Copy images by digest and restore files by SHA-256"]
    P --> F["Verify public artifacts and publish GitHub Release"]
    P -->|Interrupted| T2["Retry the tag pipeline"]
    T2 --> P
```

1. [Validation](../.woodpecker/validate.yaml) covers ordinary PRs, manual runs and the two protected branches. An ordinary PR uses no publication secrets. Its [image matrix](../.woodpecker/image.yaml) tests the runtime on the builder's native platform.
2. [Main](../.woodpecker/release-pr.yaml) uses GitHub's merged PR record. An ordinary merge maintains one release PR. `breaking` selects major, `feature`, `enhancement` or `refactor` selects minor, other changes select patch. A stale main run stops. Use the newest main run to refresh the PR.
3. The bot's push to `next-release/main` checks each candidate image separately before building. Buildx exports a local OCI layout without credentials. `uci stage` puts it under `candidate-<head-sha>`. [Consumer smoke](../.woodpecker/candidate.yaml) runs the staged wrapper and base together. It tests a small fixture, including OCI labels and provenance. UCI compares candidate digests before and after smoke.
4. `uci seal` verifies the protected lint, unit and image build records, then stores the PR number, repository, head, tree, version, environment, successful checks and artifacts in `uci/manifests`. The required `uci/candidate` status shows the manifest digest. Check the latest head before approving. A new release PR starts as a draft. Updating a pre-existing PR preserves its draft state.
5. The [Go controller](../internal/release/) checks the merged tree, manifest, both candidate statuses as of `merged_at` and availability of each source manifest and blob. The lightweight tag targets GitHub's exact `merge_commit_sha`, even when main has advanced. The images retain their tested candidate revision. The version comes from `CHANGELOG.md`. UCI accepts stable `vX.Y.Z` tags.
6. [Publication](../.woodpecker/release.yaml) copies each index by digest. A separate client pulls the release tag with consumer access, checks the digest and verifies the contents of both platforms. Files are restored from OCI and verified against the recorded SHA-256. GitHub Release is published last. Only the controller itself is compiled during bootstrap until a released base containing `uci` is pinned.

[ready-release-go](https://github.com/woodpecker-ci/plugin-ready-release-go/blob/4.2.0/src/cmd/release.ts) coupled release creation to its own ref selection. UCI controls release preparation and tag creation separately. Do not run both publishers.

## Reuse

[Protected checks](../.woodpecker/checks.yaml) store lint and unit successes independently in `uci/checks`. Keys include the repository, operation, Git tree, declared environment and actual OS/architecture. The tree covers the Taskfile, dependencies, source and workflow configuration. Bump the environment in [the settings](../.uci.json) when external inputs change. Keep metadata-dependent checks out of this cache unless their inputs are included.

PRs cannot write records. Set `UCI_STATUS_OWNER` only for an enforced, pinned PR validation workflow and identical runner environment. Then main can reuse the latest Woodpecker validation success for a same-repository PR with a matching tree, trusted creator and pipeline URL. Otherwise the checks run again. A changed changelog changes the tree. Format and workflow checks still run on protected pushes.

### Candidate approval

On the current release PR head, open both checks. They must link to the same successful workflow in the latest protected push.

| GitHub status | Who sets it | What to check |
| --- | --- | --- |
| `uci/candidate` | UCI | The description contains the approved manifest digest. |
| `ci/woodpecker/push/candidate` | Woodpecker | The candidate workflow finished successfully, including smoke for images. |

Validation sets `uci/candidate` to pending before artifact work. The candidate workflow reports failure or seals the manifest. An earlier failure or cancellation can leave UCI pending. Always check Woodpecker too.

Before merge, `uci authorize` checks the latest reported attempt. After merge, UCI uses [GitHub statuses](https://docs.github.com/en/rest/commits/statuses) as of `merged_at`. A later restart cannot approve a missing result or invalidate an approved release. If Woodpecker cannot post to GitHub, hold the merge until the [live run and GitHub agree](readiness.md#before-merging-a-release-pr).

### Candidate retries

`uci preflight NAME` runs after the image's concurrency lock. A read-only step checks the open release PR, head, tree, environment, platform, version, image name and digest. The build steps receive only a decision in `.uci/build.json`. It is specific to the image and pipeline attempt. Pull requests and manual runs always build.

- On a miss the builder tests the runtime and exports the release image. After both steps pass, `uci stage` validates the local layout and stores the success record in `uci/checks` before creating the private candidate tag. A lost response after the upload is safe to retry.
- On a hit the pinned RevoTale wrapper checks mandatory metadata and skips the two Buildx actions. The plugin steps still start. Staging rechecks the protected record and digest. Smoke runs against the staged images.
- A registry error, missing proof, changed digest or missing sealed image stops the pipeline. Keep records for the lifetime of the corresponding candidate. An interrupted build with no staged tag can run again.

| Retry after switching both pins | Product Buildx calls | Smoke fixture builds |
| --- | ---: | ---: |
| One of two images staged | 2 | 1 |
| Smoke failed after both images staged | 0 | 1 |
| Publication failed | 0 | 0 |

### First release

This repository uses the verified v0.1.8 base and Buildx wrapper until UCI can publish itself. This wrapper enforces the four required labels. It can still repeat Buildx on a candidate restart. Staging keeps the original verified digest.

1. A credential-free step runs `task uci:bootstrap` on Linux ARM64. It builds the controller with Go 1.27.3 and prints its SHA-256.
2. Each protected step copies the controller to its own `/tmp/uci`. The checksum in the reviewed workflow must match before it runs. If the controller changes, rebuild from a clean checkout and update every `install-uci` anchor in the same PR. Never copy a checksum from an untrusted run.
3. After a successful release, allowlist the verified Buildx tag and index digest. Pin both new images in all workflows. Replace bootstrap and checksum commands with direct calls to `/usr/local/bin/uci` from the pinned base. Keep `uci_image` on both candidate targets and update [the environment](../.uci.json).
4. Let the first candidate with the new pins pass, then restart that same protected push. Both product steps should log `Reusing verified candidate` with their original digests. Only the smoke fixture should invoke Buildx.

### Approve the candidate builder

This extra approval applies when shipping the privileged Buildx plugin itself. An ordinary application uses the already approved, digest-pinned plugin.

1. Hold the protected `next-release/main` push for approval. Check the bot branch, exact head SHA and workflow. Ensure only the staging service can create the immutable candidate tag.
2. On the Woodpecker server, allow the exact private reference `<UCI_REGISTRY>/revotale/ci/buildx:candidate-<full-head-SHA>` in `WOODPECKER_PLUGINS_PRIVILEGED`. Apply the server configuration. Keep execution on the isolated builder. Never allow the whole repository without a tag.
3. [Approve the blocked push](https://github.com/woodpecker-ci/woodpecker/blob/v3.21.0/server/pipeline/approve.go#L38-L54). If the original run already failed at smoke, verify the staged digest, then [restart that push](https://github.com/woodpecker-ci/woodpecker/blob/v3.21.0/server/pipeline/restart.go#L39-L96). A new manual event cannot seal a candidate.
4. Verify `uci/candidate` for this revision. Remove the temporary entry when the run finishes. Repeat for a new SHA or a smoke retry.

## Operator setup

Complete these steps **before enabling release writes**. The repository cannot grant or restrict server permissions. Use [the readiness checklist](readiness.md) to verify them.

- Use Woodpecker 3.21 with a separate builder host. Keep host volumes and repository-wide privilege disabled. Restrict privileged plugin execution independently of PR YAML. Allow only the exact pinned wrapper from [image.yaml](../.woodpecker/image.yaml) and the approved private candidate reference. Give the agent pull-only access to those private images. Never give pull credentials to PR commands.
- Block untrusted execution until approval. A trusted controller outside the PR checkout runs `uci authorize` with the PR event, repo, default branch, PR number and head SHA. Set `UCI_TEAM` to the GitHub team slug, `UCI_REVIEW_BOT` to the bot login and `UCI_REVIEW_TOKEN` to a read-only token for members, repository contents, PRs and commit statuses. Recheck before build and merge. Require successful validation. A team approval for the current SHA can override a bot objection. AI approval alone requires verifiable internal pushes, signed team commits and an up-to-date base. Unknown origin requires human approval. The command checks existing reviews. The operator supplies the review provider and enforcement.
- Require PRs into main and current-base checks. Reserve `next-release/main` for the bot in this repository. Reject forks using that name. Only the publisher can create stable tags. Deny moving or deleting them. Use one trusted merge gate to select ordinary PR checks or the [two release statuses](#candidate-approval). Set `UCI_CANDIDATE_OWNER` to the GitHub login posting `uci/candidate` and `UCI_WOODPECKER_OWNER` to the login posting Woodpecker statuses. Supply both non-secret logins to the external `uci authorize` and to the `uci main` and `uci publish` steps. Keep the default Woodpecker status format. Only `UCI_STATUS_OWNER` opts into PR reuse. Do not merge a legacy release PR until the new candidate succeeds.
- Set the non-secret `UCI_REGISTRY` at [workflow evaluation](https://woodpecker-ci.org/docs/usage/environment), e.g. `registry.example/team` without a scheme or trailing slash. Each project appends its own path. Here the steps pass `registry.example/team/revotale/ci` as `UCI_STORE`. `UCI_PUBLIC` is the destination prefix, here `ghcr.io/revotale/ci`. Both require credentials. Enforce immutable candidate and release tags, a single authorized writer and TLS. No registry implementation is required by name.
- Protect [secrets](https://woodpecker-ci.org/docs/usage/security-boundaries) by event **and** trusted ref and configuration. Event-only restrictions allow other pushes to request the same secrets in their own YAML. Restrict pushers or enforce this at the server. Never approve arbitrary workflows with these credentials.

| Secret | Where used |
| --- | --- |
| `uci_read_token` | Protected pushes, read PRs, commits and statuses |
| `uci_store_username`, `uci_store_password` | Write private records on protected pushes, archive superseded candidate tags |
| `uci_reader_username`, `uci_reader_password` | Read private records and artifacts during preflight, smoke, main and tag verification |
| `uci_status_token` | Protected candidate push only, read PRs and contents, write commit statuses as `UCI_CANDIDATE_OWNER` |
| `forge_token` | Main and protected tags, contents and PR writes plus status reads |
| `registry_username`, `registry_password` | Publish to GHCR on protected tags only |

Publication always requires credentials. For public images, verification uses anonymous pulls. For private releases only, pass a separate read-only account in `UCI_CONSUMER_USERNAME` and `UCI_CONSUMER_PASSWORD` to the publish step. Never reuse the publisher token.

Use a registry supporting OCI 1.1 artifacts and tag-only deletion. Zot is one option to evaluate. A verified revision marks earlier sealed candidates of the same PR `obsolete-<sha>`, even across failed revisions. Configure automatic retention for obsolete tags, seven days by default. Preserve active, published and retry inputs. Review orphaned incomplete uploads separately.

## Retry

| Failure | Recovery |
| --- | --- |
| PR creation after branch push | Restart the current main pipeline, then the protected release branch push if it timed out waiting for the PR. |
| A new main push ran while the previous tag was missing | Restart the original release merge first. After its tag exists, restart the newest main push. |
| Release PR closed without merging | Reopen that PR or prepare a fresh revision. Another PR cannot inherit the sealed manifest. |
| Smoke or staging | Fix permissions or infrastructure and retry the candidate push. A changed source requires a new candidate. |
| Tag creation or lost GitHub response | Retry the original merge pipeline. An identical tag is accepted. A different SHA stops the run. |
| Consumer cannot pull the tag | Fix package visibility or the reader account. Restart the tag pipeline. The same digest is verified again. |
| Partial image copy or asset upload | Retry the tag pipeline. Matching artifacts stay untouched. Only a known empty GitHub `starter` on the matching draft can be removed and reuploaded. A late retry preserves a newer stable release as Latest. |
| Unexpected digest, foreign status, inconsistent draft or missing manifest | Stop and investigate. Restore the approved bytes or prepare a new version. Never move a published tag. |

Publication across packages is not atomic. After a retry, compare the release PR's status digest with the stored manifest, verify each public index digest and confirm the Git tag still resolves to the recorded merge. See [local checks](local-verification.md).

## Consumer setup

Keep workflow YAML in the consumer repository. Start with [native image checks](../examples/woodpecker.yaml) or [file checks](../examples/task-workflow.yaml). Pin a verified release containing `uci` before adding promotion. Replace the bootstrap commands with the installed `uci` binary. Use the main and tag workflows above with the consumer's own destination and secrets. Keep the final workflow named `candidate.yaml`. Run `uci pending` on the protected release branch during validation and `uci failure` if the candidate workflow fails. The trusted workflow must require smoke before `uci seal` for images.

For a file-only project, use settings such as

```json
{"environment":"pinned-toolchain-and-runner-v1","images":[],"files":["dist/app-linux-arm64","dist/app-linux-amd64"]}
```

On the protected release branch push, run [validate](../.woodpecker/validate.yaml) and [checks](../.woodpecker/checks.yaml) first. Set `depends_on: [validate, checks]` on the file candidate workflow. Missing or mismatched lint or unit records block `uci seal`.

Run these three steps in a fresh workspace on the same platform as the checks. Keep the controller in the pinned base image.

| Step | Access | What it does |
| --- | --- | --- |
| `uci restore` | Read PR and private registry | Verify the whole file set and restore matching bytes to `.uci/assets/`. |
| `uci files` | No secrets | On a miss run `task build` then `task test:artifact` with only PATH and HOME. Record the tested hashes. |
| `uci seal` | Read PR, write private registry and status | Recheck the hashes, store files, then record the manifest digest on the PR. |

Use distinct filenames even after lowercasing. A missing file before sealing repeats the single build task for the set. Changed hashes or a missing sealed file stop the release. File-only projects omit Docker jobs and public registry credentials.

For images, run `uci version` and `uci preflight NAME` in each image workspace. Use the pinned wrapper with `uci_image: NAME` on both the native test and the multi-platform export to `.uci/layout`. Run `uci stage NAME` there. After all images are staged, run `uci snapshot`, the project's consumer smoke and `uci seal`. For mixed releases, run `restore` and `files` in the smoke workspace before the single final `seal`.

## Historical verification

The following results describe earlier workflows and released images. They do not verify the new promotion path.

### Local verification, 2026-11-13

The wrapper now passes required OCI metadata directly to upstream Buildx,
without comma-separated env encoding. Missing, empty and whitespace-only
values fail before building.

- Dev Container: lint, unit tests, module verification and format/fix checks passed. Regression tests cover special characters, required fields and environment-file failures.
- Woodpecker CLI 3.19.0 with Docker: the PR workflow passed both image matrices, YAML validation, formatting, lint and unit tests. No publication step ran.
- Consumer smoke: the local wrapper built and exported an OCI image; integration checks passed for required labels, the comma-containing description and upstream provenance labels.
- File-artifact example: a temporary consumer checkout ran `examples/task-workflow.yaml` with the local base image. It built the real wrapper binary once, verified its checksum and startup in the artifact step, and skipped publication for the PR event.
- Docker example: a temporary consumer checkout ran `examples/woodpecker.yaml` with local images and the real Buildx Dockerfile. Both build targets passed through the wrapper, with a comma-containing description and cache export/import. Repository metadata was supplied through `--env` to work around the CLI 3.19.0 `--repo` bug; publication was skipped.
- Architecture coverage: ARM64 artifact and release builds plus full consumer smoke; AMD64 artifact build and executable startup under emulation.

Use [the local commands](local-verification.md) to reproduce these checks.
They do not establish registry publication or server-side permissions.

### Published verification, 2026-11-14

Release [v0.1.8](https://github.com/RevoTale/ci/releases/tag/v0.1.8)
published both images for `linux/arm64` and `linux/amd64`:

- Base: `sha256:c59b01e74acd309c9c775f594917df6d9f8cad93fdfa7f40408aebeb5140f414`
- Buildx: `sha256:bbd7e0a849e2e87c6e1bbecc6f8caf7fae0849b84b7e6abab34af07f9b1657b9`

The published images passed the consumer smoke locally through Woodpecker CLI,
pulled by these index digests. Required labels, the comma-containing description
and provenance checks passed.

[Tag pipeline #79](https://ci.revotale.com/repos/4/pipeline/79) published both
images successfully, but its consumer step failed because the active server's
privileged allowlist still contained only Buildx v0.1.6 and v0.1.7.

After deploying the updated allowlist,
[server smoke #87](https://ci.revotale.com/repos/4/pipeline/87) passed for both
the v0.1.8 bare tag and its exact digest-pinned reference. Each built the consumer
and verified the required OCI labels, including the comma-containing description
and custom label. Tag provenance was checked in the local published-image smoke;
the server rerun used a PR event and checked permissions, builds and labels.

The temporary verification PR was closed without merging. Release images were
not rebuilt or republished, so the index digests above remain unchanged.
The published components are ready for consumer migrations following
[the migration guide](migrate.md); each repository still needs its own checks,
secrets, release and deployment paths verified before switching CI.

Changing Compose environment requires container recreation; restarting an
existing container does not apply the new environment. Preserve both the bare
tag and exact digest-pinned Buildx reference in the allowlist.
