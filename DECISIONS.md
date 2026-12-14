# Decisions

Current agreed decisions. Implementation may still be pending.

| We do | Why |
| --- | --- |
| Show changes and get approval before editing. Commit and push only when requested. | We review the actual changes together. |
| Review CI changes from the consumer's point of view and check the alternatives and failure cases in [the review guide](AGENTS.md#reviewing-a-ci-change). | We want each decision to be easy to understand and to hold up when checked from different sides. |
| Keep workflow YAML in each repository. | Execution stays visible in Git without a server-side configuration extension or generator. |
| Prefer official plugins, images and native configuration. | Keep dependencies and custom code small. No Bash helper scripts. |
| Build shared functionality in `RevoTale/ci`. Extract to `woodpecker-toolkit` only when it helps other people too. | Sharing code between our own repos alone does not justify another dependency. |
| Write the full image and version in each step, without image anchors. | See what each step uses, change versions independently when bugs occur, and see exactly which steps a dependency bump affects in the Git diff. |
| Use Taskfile for project commands. Require `task lint` and `task test:unit`. Invoke tasks explicitly through workflow `commands` or Dockerfile `RUN`. | Local development and CI use the same commands. |
| Use official `woodpecker-cli exec` with the Docker backend for local workflow verification. | Vladyslav requested local execution because cloud CI is currently unavailable. |
| Add optional Task commands when the project implements that capability. Invoke each check once through workflow steps or Dockerfile targets. Use native plugins for image builds and publication. | Keep a consistent contract without empty tasks or extra custom code. |
| Prefer Debian Trixie for our toolchain. Allow Alpine where appropriate and scratch or distroless for suitable runtime images. | Keep environments consistent without forcing a full distribution into every image. |
| Manage Task through Go module tools and install its binary into the toolchain image. | Keep the tool version in the module and make `task` directly available. |
| Run independent checks in parallel, once per pipeline for the same inputs and environment. Share validation across artifact workflows instead of repeating it in each workflow or matrix entry. | Work that only needs to run once must not be duplicated. |
| Test the assembled environment in an `artifact-test` Dockerfile target. Build `release` from the same runtime stage. | Reuse matching build layers without a temporary registry or custom image-loading scripts. See [the reasoning](ARTIFACT_TESTING.md). |
| Run artifact tests and non-release builds on the builder's native platform. Additional check platforms are opt-in. | One native platform is enough for default checks. |
| Build and publish ARM64 and AMD64 images only on release tags by default. Cross-compile Go where possible. | Consumers pull the matching platform without requiring emulation for compilation. |
| Use explicit Buildx cache export and import between steps. | Reuse layers within the workflow. Persistent or cross-project cache remains an operator choice. |
| Declare each image's context, Dockerfile and full registry path. | Support multiple images without requiring an `IMAGE_PREFIX` convention. |
| Require non-empty `title`, `description`, `authors` and `licenses` in our Buildx wrapper. Pass their values directly to the official Buildx Go implementation. | Vladyslav requires enforced image metadata. The plugin's comma-separated labels cannot preserve these values. We accept its Go dependencies to retain enforcement without maintaining build or push logic. |
| Declare the actual author in image metadata. Use `Liakhovskyi Vladyslav` for these images. | Authorship should be explicit, not inferred from the organization or CI actor. |
| Use Go for necessary custom logic, with named functions, strict golangci-lint, gofmt and go fix checks. | Keep the small amount of custom code readable and checked. |
| Validate PRs, default-branch pushes and manual runs. Publish artifacts from tags after checks pass. | Avoid duplicate push and PR checks on working branches while keeping default-branch validation and release preparation. |
| Use `v`-prefixed release tags by default. Let consumers change the tag filter. | Keep our convention without imposing it on every project. |
| Merge release changes through PRs. Let ready-release-go create the tag and forge release. | Keep the official release flow without project-owned JS or TS. We accept that a concurrent merge can enter the tag after the changelog was approved. Revisit if the release must match the exact tested merge commit. |
| Keep forge and registry credentials in Woodpecker secrets with access limited to the events that need them. | Keep credentials out of Git and untrusted PR checks; allow platforms to change. |
| Require approval before running untrusted contributions. Keep privileged builders on a separate CI machine. | Approval controls execution; the separate machine limits exposure of the homelab. Infrastructure setup stays separate from this repo. |
| Mark AI involvement as `AI: advisory`. | Keep attribution consistent with our working agreement. |
| Provide a minimal start, alternative check environments, and separate examples for Docker images and file artifacts. Add optional capabilities only when needed. | Keep consumer setup small without running duplicate workflows. |
| Reuse repeated event filters and settings through YAML anchors within each file. Keep images explicit. | Keep local rules consistent while showing each step's image and version. |
| Keep build, artifact testing and publication separate. Do not repeat completed checks through Task dependencies or rebuild file artifacts during publication. | Test the produced artifact and publish it without repeating work. |
| Pin consumed images by version and multi-platform digest. | Keep tested inputs stable while dependency changes remain visible in Git. |
| Test newly published components using the current release tag. Keep ordinary consumer references explicit. | Release smoke must exercise the new output, not an older tool version. |
| Keep separate workflows for distinct triggers or image matrices; keep final publication and its checks together. | Make the release flow easy to follow without duplicating checks. |
| Keep Updatecli as a companion tool and use only official Updatecli releases, plugins and configuration. Remove our custom runner, shared policy and integration. | Vladyslav's decision: RevoTale is moving to a Go-only stack. Private projects use only Go; public projects use pnpm only to build static files. PHP-related work is a side activity of his job and does not justify custom dependency tooling. Official Updatecli is sufficient for this public internet stack and timely security fixes. See [his full reasoning](docs/integrate-dependency-updates.md#why-i-am-making-this-change). |
