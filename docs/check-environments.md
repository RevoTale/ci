# Check environments

## Commands in workflow steps

Use `ci/base` when Go and Task are enough.

For additional tools, use a versioned project toolchain image or install
the tools explicitly before invoking tasks. A published toolchain avoids
repeating installation but needs its own build and update process.

Use Woodpecker services for databases. Integration tasks must wait for
readiness and use isolated test data.

The [services example](../examples/checks-services.yaml) uses PostgreSQL and DSN names from the fiscalization
service. Adapt these names to the consumer's Taskfile.

## Commands in Dockerfile targets

Use targets when tool installation and checks should live together in Git
without publishing a separate toolchain image.

Each target invokes a Task command. Independent targets must not inherit
from one another, otherwise checks can run twice.

The [workflow](../examples/checks-dockerfile.yaml) builds independent targets from the [example Dockerfile](../examples/Dockerfile.checks) for lint and unit tests. It assumes the tasks need only Go
and Task. Add any other tools to the `source` stage.

A database inside a build needs explicit setup and cleanup. Do not assume
a Woodpecker service hostname is reachable from a Buildx RUN instruction.
Prefer the services example for database-backed checks unless the project
already owns a self-contained database test stage.

## Cache

Docker can reuse a successful RUN layer without executing the check again.
Use `no_cache: true` on a check step when a fresh execution is required;
this also disables reuse of its other build layers.

The example does not configure persistent cache or shared cache between
parallel Buildx steps. Configure cache explicitly when needed.

## Connect build and publication

Copy one checks example to `.woodpecker/validate.yaml`.

Remove lint and unit steps from the selected artifact workflow, together
with references to those steps. Add this at workflow level:

    depends_on: [validate]

Keep PR and manual triggers in both workflows. Keep default-branch pushes
in validation only. Remove tag triggers from the checks examples for UCI.

For [UCI promotion](release.md#consumer-setup), use protected lint and unit
checks on pushes to the default and release branches. Exclude the bot's release
PR from ordinary PR jobs. Build, test and seal files in one candidate workspace.
On the release tag, publish the sealed artifacts without rebuilding them.

Do not also invoke `task ci` if it repeats the checks already declared here.

## Build context

Use `.dockerignore` to exclude `.git`, `.build-cache` and temporary credentials
from the build context when using `COPY . .`. Cache output belongs outside the image.
See this repository's [.dockerignore](../.dockerignore).
