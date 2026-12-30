# RevoTale CI

Use these images and workflows in your Woodpecker repository. Start with PR checks. Add UCI when you want to approve tested artifacts and publish them without rebuilding.

[GitHub Actions builds and releases RevoTale/ci itself](docs/repository.md). Woodpecker projects choose their own [candidate and release registries](docs/release.md#registry-settings).

[Migrate a repository](docs/migrate.md) ·
[Dependency updates](docs/integrate-dependency-updates.md) ·
[Woodpecker release flow](docs/release.md) ·
[Readiness checklist](docs/readiness.md) ·
[Releases](https://github.com/RevoTale/ci/releases)

## Choose a workflow

1. Start with `task lint` and `task test:unit`. **Both are required.**
2. Pick one row below. Keep the workflow in your repository.
3. Open a PR. Verify `lint` and `unit` in Woodpecker. For standalone checks, require the workflow status in GitHub.

| What you ship | Start here | Required for that output |
| --- | --- | --- |
| No artifact | [Minimal start](#minimal-start) | Just the two checks |
| Docker image | [Buildx example](examples/woodpecker.yaml) | Dockerfile targets `artifact-test` and `release`, plus the four fields below |
| Binary or archive | [Task example](examples/task-workflow.yaml) | `task build` then `task test:artifact` on the same files |
| Both | [Shared validation](docs/optional-steps.md#keep-checks-in-one-place) | Run both artifact paths after one set of checks |

**Optional** — service tests, additional test platforms, persistent cache and Updatecli. Keep existing project checks. Image releases also require a consumer smoke test before merging the release PR.

These standalone examples run lint and unit on PRs, manual runs and default-branch pushes.
Only PRs and manual runs build and test artifacts. The examples never publish.

### Required Docker settings

Use the pinned RevoTale Buildx plugin for each Docker build. Fill in the real values for your project.

```yaml
settings:
  title: payments
  description: Processes payment notifications
  authors: RevoTale
  licenses: MIT
```

The wrapper rejects missing or blank fields. UCI checks these OCI labels on every selected platform before and after publication. [Extra labels](tests/consumer/smoke.yaml) are optional.

## Minimal start

Enable the repository in Woodpecker. From the repository root, run `task lint` and `task test:unit` to confirm both tasks exist and pass. If Go and Task provide all the tools they need, save this as `.woodpecker.yaml`:

```yaml
when:
  - event: [pull_request, manual]
  - event: push
    branch: ${CI_REPO_DEFAULT_BRANCH}

steps:
  - name: lint
    image: ghcr.io/revotale/ci/base:v0.1.8@sha256:c59b01e74acd309c9c775f594917df6d9f8cad93fdfa7f40408aebeb5140f414
    depends_on: []
    commands: [task lint]

  - name: unit
    image: ghcr.io/revotale/ci/base:v0.1.8@sha256:c59b01e74acd309c9c775f594917df6d9f8cad93fdfa7f40408aebeb5140f414
    depends_on: []
    commands: [task test:unit]
```

Open a pull request. In Woodpecker, look for two parallel steps, `lint` and `unit`. Open a failed step to see the output of its Task command.

**Optional AI review.** Run the reviewer in a separate Woodpecker workflow or GitHub Action. Make its status required in GitHub only if it should block merging. UCI needs no reviewer or review token.

If your tasks need extra tools or services, choose a [check environment](docs/check-environments.md).
Add [optional steps](docs/optional-steps.md) for capabilities the project uses.

## Optional Docker releases with UCI

```mermaid
flowchart TD
    A["Allow the PR run in Woodpecker"] --> B["Validate, then build on the isolated host"]
    B -->|ci/ready| C["Merge to main"]
    C --> D["Update one release PR"]
    D --> E["Test natively, stage selected platforms"]
    E --> F["Consumer smoke and manifest digest"]
    F -->|ci/ready| G["Merge release PR"]
    G --> H["Tag the GitHub merge SHA"]
    H --> I["Copy by digest, verify, publish GitHub Release"]
```

By default, release images support Linux ARM64 and AMD64. For a service that runs only on AMD64, [set `imagePlatform` once](docs/release.md#image-platforms) to skip the ARM64 build.

In the [full Woodpecker example](examples/woodpecker-release/.woodpecker/), [`ci/ready`](docs/readiness.md#required-merge-check) waits for both native image builds on ordinary PRs and for the tested candidate on release PRs. AI review is separate.

The pinned v0.1.8 base has no `uci` command. Keep your current publisher until
a release containing UCI passes smoke and you complete [operator setup](docs/release.md#operator-setup).
See [what to copy and adapt](docs/release.md#consumer-setup).

[Real Dockerfile](images/go-task/Dockerfile) ·
[Why tests live in Dockerfile targets](ARTIFACT_TESTING.md) ·
[Multiple images with a matrix](examples/woodpecker-release/.woodpecker/image.yaml)

## Shared components

| Component | When to use it |
| --- | --- |
| `ghcr.io/revotale/ci/base` | Run Go and Task commands on Debian Trixie. |
| `ghcr.io/revotale/ci/buildx` | Build a Docker image and publish it with the project’s name, purpose, authors and license. |

Both images support Linux ARM64 and AMD64.

## Agent and credentials

Keep builder privileges on an isolated machine. Require approval for untrusted
code before execution. PRs have no registry or publication credentials. See
[the required server controls and secrets](docs/release.md#operator-setup)
before enabling privileged builds or releases.

## Dependency updates

Updatecli is a companion tool. Use only official Updatecli releases, plugins
and configuration. This repository does not maintain an Updatecli image,
shared policy, custom updater or scheduled dependency workflow.

See [Vladyslav's decision and the official integration references](docs/integrate-dependency-updates.md).

## What is enforced

Our Buildx wrapper requires `title`, `description`, `authors` and `licenses`.
It rejects missing, empty and whitespace-only values before building. It does not validate their meaning.
A workflow that bypasses the wrapper also bypasses these checks.

The wrapper adds metadata directly to the official Buildx implementation as label
values. Commas, quotes and newlines are preserved without env-list escaping.
Build and push behavior comes from upstream; Docker startup uses its entrypoint.
An unreadable or invalid explicit `PLUGIN_ENV_FILE` fails before building.

When upgrading Buildx, update both its image in `images/buildx/Dockerfile` and
its Go module in `go.mod` to the same upstream release. The `v6.1.2` release
is pinned by commit `333eea4b28938eeca6e5280ed972f7150c56569f`: upstream's module
path lacks `/v6`, so Go cannot consume that release tag directly.
Update the reported upstream version in `internal/buildx/buildx.go` too.

Keep image versions explicit in every step so dependency updates show
exactly which steps change.

## For contributors and AI agents

| What do you want to change? | Where to start |
| --- | --- |
| Checks in a consumer repository | Start with [examples](examples/) and the [migration guide](docs/migrate.md). Each consumer owns its workflow YAML. |
| Tools shipped in the CI images | See the [Dockerfiles](images/) and [Task version](images/go-task/go.mod). For required labels, see the [Buildx wrapper](internal/buildx/) and its tests. |
| Woodpecker release workflows | Follow the [example](docs/release.md#flow) from PR through [retry](docs/release.md#retry). |
| How this repository builds and publishes | Read [GitHub Actions and release recovery](docs/repository.md). |
| A CI rule | Read [why we chose it](DECISIONS.md). Check where it applies in the code, workflow or server settings. |

Read [AGENTS.md](AGENTS.md) and [DECISIONS.md](DECISIONS.md) before proposing changes.
[Run the Woodpecker example locally](docs/local-verification.md) without a server.

Build shared functionality here. Propose extraction into
[woodpecker-toolkit](https://github.com/RevoTale/woodpecker-toolkit)
only when it provides clear value outside RevoTale.
