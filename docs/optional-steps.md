# Optional CI steps

Choose [Task commands](../examples/task-workflow.yaml) for file artifacts
or [Buildx](../examples/woodpecker.yaml) for Docker images.

## Choose capabilities

`task lint` and `task test:unit` are required.
Keep other steps only when the project implements that capability.

| Command | Responsibility |
| --- | --- |
| `task test:integration` | Test interactions with services or other components. |
| `task build` | Produce artifacts in the workspace, such as `dist/`. |
| `task test:artifact` | Check the built artifacts without rebuilding them. |
| `uci restore` then `uci files` | Reuse the verified file set or build and test it in the candidate workflow. |
| `uci seal` | Record tested files and image digests on the protected candidate push. |
| `uci retire` | After `seal`, archive older candidates using a separate account. |
| `uci publish` | Promote approved artifacts on the matching Git tag. |

Each project implements its own Task commands.
CI does not discover them automatically; a configured but missing task fails.

```mermaid
flowchart LR
    L["lint"] --> B["build"]
    U["unit"] --> B
    I["integration · optional"] -.-> B
    B --> A["test:artifact"]
    A --> P["seal candidate"]
    P --> T["retire older candidates"]
    T -.-> R["publish · tag only"]
```

Every project runs lint and unit. File releases also require build and artifact tests. Docker releases require [image metadata](../README.md#required-docker-settings), artifact tests and consumer smoke.

## Add integration tests

Add this step to the selected workflow and provision any services it needs:

```yaml
  - name: integration
    image: ghcr.io/revotale/ci/base:v0.1.10@sha256:c44a329a80dda8246f6cd723fc3bdcf04de72f38643ef456da574a6b54f6a1e8
    depends_on: []
    commands: [task test:integration]
```

Add `integration` to the existing dependencies of the first build step:

- Task workflow: `build.depends_on: [lint, unit, integration]`.
- Docker workflow: `test-image.depends_on: [lint, unit, integration]`.

Integration tests run once, in parallel with lint and unit tests.

## Add release publication

Use [the promotion guide](release.md#consumer-setup). Keep the examples free of production secrets.

## Keep checks in one place

Choose one starting workflow. Do not combine the complete examples:
both already contain lint and unit tests.

When several artifact workflows need the same checks, move those checks
into one `.woodpecker/validate.yaml` and remove their local copies.
Each artifact workflow then declares:

```yaml
depends_on: [validate]
```

Remove references to the moved checks from step-level `depends_on`;
the workflow dependency now gates all artifact steps.
Keep validation event filters compatible with the dependent workflows.
See the example [validation workflow](../examples/woodpecker-release/.woodpecker/validate.yaml) and
[image matrix](../examples/woodpecker-release/.woodpecker/image.yaml).

```mermaid
flowchart LR
    V["Shared validation · once"] --> D["Docker image workflow"]
    V --> F["File artifact workflow"]
```

Only validation is shared here. Keep each file artifact's
build → test → seal steps in the same workflow so they share its files.

Do not repeat the same check through both Task and a plugin.
Check Task dependencies too: `build` must not rerun tests already completed
by CI, and `publish` must not rebuild the tested artifact.

PR, default-branch push and release-tag pipelines remain separate.
Protected pipelines can reuse matching [successful checks](release.md#reuse).

## Reuse event filters locally

The examples define event mappings as YAML anchors and reuse them in `when`.
Keep the release tag filter in the publication workflow.

Anchors do not cross file or repository boundaries. They reduce local
duplication; they do not centrally enforce organization policy.

Keep image names and versions explicit in every step.

## Configure the environment

Choose explicit images containing the tools each step needs.
Add services required by integration tests.

Steps in one workflow share workspace files, not installed packages or
running processes. Separate workflows do not share the workspace.

Scope [credentials](release.md#operator-setup) to their protected steps.

## Docker images

Use the Buildx example for image builds and artifact checks.
Do not duplicate these operations with Task steps.

Artifact tests and non-release builds omit `platforms`, using the BuildKit
builder's native platform. With our local builder, this is the CI agent's
platform. A remote builder uses its own platform.

For UCI releases, select [image platforms](release.md#image-platforms) in
`.uci.json`. Set `platforms` on a check step only to test additional targets.
Building both release platforms still runs `artifact-test` natively by default.

The Task example does not configure cross-compilation. Its commands own
their build targets; keep checks native unless the project opts in.
