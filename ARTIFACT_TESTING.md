# Test the runtime and the release image

The [base Dockerfile](images/go-task/Dockerfile) and [Buildx Dockerfile](images/buildx/Dockerfile) share this pattern.

```text
runtime
├── artifact-test   run commands on the builder’s native platform
└── release         ship the runtime without the test layers
```

In the [Woodpecker image workflow](examples/woodpecker-release/.woodpecker/image.yaml), Buildx checks the tools inside the image and reuses matching layers for `release`. This works without loading a local image archive as a Woodpecker step.

Native tests alone cannot verify the published digest. The [candidate workflow](examples/woodpecker-release/.woodpecker/candidate.yaml) runs a consumer against the staged images. UCI checks the digests before and after smoke, then records them for [publication and retries](docs/release.md#retry).

See [GitHub Actions](docs/repository.md) for how RevoTale/ci tests and publishes its own images.
