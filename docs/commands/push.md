# push

The `push` command uploads container images and Helm charts from a bundle to a registry.

## Usage

```bash
capsailer push --bundle <bundle-file> [options]
```

## Description

The `push` command performs the following actions:

1. Finds the registry service in the specified namespace (or uses the provided external registry)
2. Sets up a Helm chart repository if needed (for internal registry only)
3. Loads images from the bundle without requiring Docker or skopeo
4. Pushes images directly to the registry using built-in container registry library
5. Publishes Helm charts to the chart repository using direct HTTP API calls (for internal registry only)

Unlike many similar tools, Capsailer doesn't rely on external dependencies like Docker or skopeo to push images and charts, making it truly self-contained and perfect for air-gapped environments.

`--bundle` also accepts a plain `docker save` archive, such as the image bundles vendors ship. See [Pushing a vendor `docker save` archive](#pushing-a-vendor-docker-save-archive).

## Options

| Option | Description |
|--------|-------------|
| `--bundle` | Path to a Capsailer bundle (file or directory) or a `docker save` `.tar` archive |
| `--namespace` | Kubernetes namespace where the registry is deployed |
| `--external-registry` | URL of an external registry to push to |
| `--username` | Username for authentication with the registry. Without it, credentials come from `~/.docker/config.json` |
| `--password` | Password for authentication with the registry |
| `--kubeconfig` | Path to the kubeconfig file |
| `--skip-tls-verify` | Skip TLS certificate verification when pushing to the registry. TLS is verified by default |
| `--image` | Push only a specific image from the bundle |
| `--target-prefix` | Repository path placed in front of every pushed image, for example `airgap` |
| `--keep-source-registry` | Keep an explicit source registry as a path element (`quay.io/foo/bar` becomes `<registry>/quay.io/foo/bar`) |
| `--dry-run` | Print the `source -> destination` mapping for `--bundle` and push nothing. Needs no cluster access when `--external-registry` is not given |

## Examples

```bash
# Push all images and charts from a bundle to the registry
capsailer push --bundle capsailer-bundle.tar.gz --namespace my-registry

# Push artifacts from an unpacked bundle directory
capsailer push --bundle ./unpacked-bundle --namespace my-registry

# Push to an external registry
capsailer push --bundle capsailer-bundle.tar.gz --external-registry artifactory.example.com --username myuser --password mypassword

# Push a single image to the registry
capsailer push --image nginx:latest --namespace my-registry

# Push every image in a vendor docker save archive to an external registry
capsailer push --bundle nai-images.tar --external-registry 10.55.1.16:5000 --username admin --password secret

# Preview what a vendor archive would be pushed as
capsailer push --bundle nai-images.tar --external-registry 10.55.1.16:5000 --dry-run
```

## Pushing a vendor `docker save` archive

A tarball created with `docker save` contains a `manifest.json` that names each image in its `RepoTags` list. These are usually short names without a registry:

```json
[
  {
    "Config": "b5b2b2...json",
    "RepoTags": ["nutanix/nai-inference-ui:v2.8.1", "nutanix/nai-api:v2.8.1"],
    "Layers": ["layer1.tar", "layer2.tar"]
  }
]
```

Tools built on go-containerregistry (such as `crane`) cannot push this as it is. A name like `nutanix/nai-api` does not say which registry to use, so it resolves to Docker Hub or is rejected under strict validation. An archive with more than one image is also rejected outright (`tarball must contain only a single image`).

When `--bundle` points to a `.tar` file with a root `manifest.json`, `capsailer push` reads every image in the archive and rewrites each `RepoTag` to the target registry before pushing:

| `RepoTag` in the archive | Pushed as (target `10.55.1.16:5000`) |
|--------------------------|--------------------------------------|
| `nutanix/nai-api:v2.8.1` | `10.55.1.16:5000/nutanix/nai-api:v2.8.1` |
| `nginx` | `10.55.1.16:5000/library/nginx:latest` |
| `quay.io/foo/bar:1` | `10.55.1.16:5000/foo/bar:1` (or `.../quay.io/foo/bar:1` with `--keep-source-registry`) |
| `host:5000/x/y:t` | `10.55.1.16:5000/x/y:t` (or `.../host_5000/x/y:t` with `--keep-source-registry`) |

With `--target-prefix airgap`, every destination gains that path: `10.55.1.16:5000/airgap/nutanix/nai-api:v2.8.1`.

Notes:

- An image that has several tags is uploaded once and then tagged under each name.
- Entries without a `RepoTag`, and images that were pulled by digest, are skipped with a message because there is no name to push them under.
- If two entries would end up at the same destination (for example `quay.io/a/b:1` and `docker.io/a/b:1`), the second one is skipped. Use `--keep-source-registry` to keep both.
- A failure on one image does not stop the others. The command exits with an error at the end if anything failed.
- Archives compressed with gzip must be decompressed first (`gunzip nai-images.tar.gz`).
- Chart publishing is skipped, because a `docker save` archive holds images only.
- Images inside a Capsailer bundle are pushed the same way, using the `RepoTags` of each `images/*.tar`. Their names stay as they were in the manifest (`nginx:1.25` is pushed as `<registry>/nginx:1.25`) so they keep matching the references written by `capsailer build`.

## Exit Codes

| Code | Description |
|------|-------------|
| 0 | Success |
| 1 | Failed to load bundle |
| 2 | Failed to find registry |
| 3 | Failed to push images |
| 4 | Failed to push charts |

## See Also

- [Air-Gapped Deployment](../user-guide/air-gapped-deployment.md)
- [registry](registry.md) 