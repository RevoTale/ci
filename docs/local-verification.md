# Run the Woodpecker example locally

These commands exercise the [full example](../examples/woodpecker-release/.woodpecker/) and the consumer smoke fixture. For this repository’s own CI, see [GitHub Actions](repository.md).

Use the official Woodpecker CLI and a running Docker daemon. Authentication to
the Woodpecker server is not needed. Select the Docker backend explicitly so
workflow commands run in their configured images.

Run from this repository's root. On macOS with Docker contexts, point the CLI
at the active daemon:

```sh
export WOODPECKER_BACKEND_DOCKER_HOST="$(docker context inspect --format '{{.Endpoints.docker.Host}}')"
```

Use Woodpecker CLI 3.21.0 for workflow concurrency groups. Pass repository
variables explicitly for the metadata labels and registry paths. With CLI 3.21,
pass `--env CI_REPO=RevoTale/ci` alongside `--repo RevoTale/ci`. Run `task test:unit` and
`task lint` in the Dev Container. The release tests use GitHub and OCI
fixtures and cannot publish to a real registry.

## PR checks

```sh
woodpecker-cli --disable-update-check exec \
  --local --repo-path "$PWD" --backend-engine docker --timeout 20m \
  --repo RevoTale/ci --repo-default-branch main \
  --env CI_REPO=RevoTale/ci --env CI_REPO_NAME=ci --env CI_REPO_OWNER=RevoTale \
  --pipeline-event pull_request \
  --commit-sha "$(git rev-parse HEAD)" \
  --plugins-privileged ghcr.io/revotale/ci/buildx:v0.1.10@sha256:79da3bc39df77fa08f9a6ad66b9580c10ad52047bf248478af07772dcac817be \
  examples/woodpecker-release/.woodpecker
```

This runs validation, both image matrix entries and `uci-pr-ready`. The CLI does
not post [`ci/ready`](readiness.md#required-merge-check) to GitHub. The PR event excludes
registry publication and the release-PR workflow. Do not supply production
secrets for this check.

## Consumer smoke

Build the current sources into local-only image tags:

```sh
docker buildx build --load --target release \
  --file images/buildx/Dockerfile \
  --tag ghcr.io/revotale/ci/buildx:v0.0.0-local .
docker buildx build --load --target release \
  --file images/go-task/Dockerfile \
  --tag ghcr.io/revotale/ci/base:v0.0.0-local .
```

Use the local-only [smoke fixture](../tests/consumer/smoke.yaml).
The tag workflow can write releases and is unsuitable for a smoke test.

```sh
woodpecker-cli --disable-update-check exec \
  --local --repo-path "$PWD" --backend-engine docker --timeout 10m \
  --repo RevoTale/ci --pipeline-event tag \
  --env CI_REPO=RevoTale/ci --env CI_REPO_NAME=ci --env CI_REPO_OWNER=RevoTale \
  --commit-ref refs/tags/v0.0.0-local \
  --commit-sha "$(git rev-parse HEAD)" \
  --plugins-privileged ghcr.io/revotale/ci/buildx:v0.0.0-local \
  tests/consumer/smoke.yaml
```

The synthetic tag is pipeline metadata. No Git tag or image is published.
The build uses the wrapper's normal entrypoint and isolated
Docker daemon. The next step inspects the exported OCI layout with
`task test:integration`, including the description containing a comma.
It also checks the creation timestamp, commit revision and release version.
Use the CLI command above to supply the required commit and tag metadata.

Local success does not verify server scheduling, server-side permissions,
secret filters or registry publication. Published consumers still need a
successful release and explicit image digests. Keep local tags out of their workflows.
