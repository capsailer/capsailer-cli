# Capsailer

Capsailer gets container images and Helm charts into Kubernetes clusters that have no internet access.

[![Documentation](https://img.shields.io/badge/docs-capsailer.dev-blue)](https://docs.capsailer.dev/)
[![License](https://img.shields.io/badge/license-Apache%202.0-blue.svg)](LICENSE)

## The problem

An air-gapped cluster cannot pull `nginx:1.25` from Docker Hub, and the Helm charts you install still point at those public images. You have to download everything on a connected machine, carry it across, put it in a registry the cluster can reach, and change every image name to match. Doing that by hand is slow and easy to get wrong.

## What Capsailer does

1. **Build** (connected machine): you list images and charts in a manifest. `capsailer build` downloads them into one portable file. It can also rewrite the image names inside the charts so they point to your private registry.
2. **Push** (air-gapped side): `capsailer push` uploads the images to a registry, either one Capsailer deploys in your cluster or one you already have (Harbor, Artifactory, a plain `registry:2`).
3. **Install**: you use plain `helm install`. The charts already ask for the names that now exist in your registry.

Capsailer is one static binary. It does not need Docker or skopeo to build bundles or push images.

It also handles the awkward case of **vendor image tarballs**. A `docker save` file with several images named like `nutanix/nai-api:v2.8.1` cannot be pushed by `crane` and similar tools. `capsailer push` can: it gives every image a full name on your registry. See [Vendor archives](#vendor-docker-save-archives).

## Install

```bash
# Linux (amd64). Use capsailer-linux-arm64, capsailer-darwin-amd64 or capsailer-darwin-arm64 for other platforms.
curl -Lo capsailer.tar.gz https://github.com/capsailer/capsailer-cli/releases/latest/download/capsailer-linux-amd64.tar.gz
tar -xzf capsailer.tar.gz
sudo mv capsailer /usr/local/bin/

capsailer --version
```

Windows builds are on the [releases page](https://github.com/capsailer/capsailer-cli/releases/latest). To build from source you need Go 1.26 or later:

```bash
git clone https://github.com/capsailer/capsailer-cli.git
cd capsailer-cli
go build -o capsailer ./cmd/capsailer
```

## Try it in five minutes

This needs no Kubernetes cluster, only a registry to push to. Any registry works. To try it locally, start one with Docker:

```bash
docker run -d -p 5000:5000 --name registry registry:2
```

Describe what you want in a `manifest.yaml`:

```yaml
images:
  - nginx:1.16.0

charts:
  - name: hello-world
    repo: https://helm.github.io/examples
    version: 0.1.0
```

The chart starts `nginx:1.16.0`, so that image is in the manifest too. A chart only works offline if every image it starts is in the bundle. If you forget one, `capsailer build` warns you (see [Chart images](docs/commands/build.md#chart-images)).

Build the bundle on the connected machine. `--registry-url` is the registry the cluster will pull from, and it is written into the charts:

```bash
capsailer build --manifest manifest.yaml --output bundle.tar.gz \
  --rewrite-image-references --registry-url localhost:5000
```

Copy `bundle.tar.gz` and the `capsailer` binary to the air-gapped side, then check what would be pushed, and push it:

```bash
capsailer push --bundle bundle.tar.gz --external-registry localhost:5000 --dry-run
capsailer push --bundle bundle.tar.gz --external-registry localhost:5000

curl localhost:5000/v2/_catalog
# {"repositories":["nginx"]}

# Check that every image the bundle and its charts need is in the registry
capsailer verify --bundle bundle.tar.gz --external-registry localhost:5000
```

Extract the bundle into a fresh directory, and install the chart. Its image is already rewritten to your registry:

```bash
mkdir work && cd work
capsailer unpack --file ../bundle.tar.gz     # extracts into the current directory

helm template my-hello charts/hello-world-0.1.0.tgz | grep image:
#   image: "localhost:5000/nginx:1.16.0"
helm install my-hello charts/hello-world-0.1.0.tgz
```

## Two ways to run the registry

| | Registry you already have | Registry Capsailer deploys |
|---|---|---|
| Command | `push --external-registry <host>` | `registry`, then `push --namespace <ns>` |
| Images | Pushed to your registry | Pushed to a registry in your cluster |
| Charts | Stay in the bundle; `helm install` from the extracted `.tgz` | Also published to a ChartMuseum in the cluster |
| Needs | Only the `capsailer` binary | `kubectl` and cluster access |

If you already run Harbor or Artifactory, use the first column. It is the shortest path.

To use the built-in registry instead:

```bash
capsailer registry --namespace my-registry
capsailer push --bundle bundle.tar.gz --namespace my-registry

kubectl port-forward -n my-registry svc/chartmuseum 8080:8080 &
helm repo add local-charts http://localhost:8080
helm install my-hello local-charts/hello-world
```

## Vendor `docker save` archives

If a vendor gave you a tarball made with `docker save`, push it directly. Every image gets a full name on your registry:

```bash
# See the new names first
capsailer push --bundle nai-images.tar --external-registry harbor.example.com:5000 --target-prefix nai --dry-run

# Push them (password read from stdin so it does not end up in your shell history)
capsailer push --bundle nai-images.tar --external-registry harbor.example.com:5000 --target-prefix nai \
  --username admin --password-stdin --jobs 4 < password.txt
```

`nutanix/nai-api:v2.8.1` becomes `harbor.example.com:5000/nai/nutanix/nai-api:v2.8.1`. Gzipped archives work too.

## Commands

| Command | Description |
|---------|-------------|
| `init` | Check a manifest and show a summary |
| `build` | Download images and charts into a bundle |
| `registry` | Deploy a registry and ChartMuseum in Kubernetes |
| `push` | Push images (and charts, for the built-in registry) |
| `verify` | Check that a registry holds every image a bundle needs |
| `unpack` | Extract a bundle |

Run `capsailer <command> --help` for all options.

## What is needed where

| Task | Needs |
|------|-------|
| `init`, `build` | Internet access. Image credentials are read from `~/.docker/config.json`. Charts can come from private repositories and OCI registries (see [Private charts](docs/user-guide/creating-manifests.md#private-charts)) |
| `push --external-registry` | Network access to the registry |
| `registry`, `push` to the built-in registry | `kubectl` and cluster access |
| `registry` in an air-gapped cluster | `docker`, only to load the `registry:2` image from a bundle |
| `push --image` | A running local Docker daemon |

## Limitations

Read [Limitations](docs/limitations.md) before you depend on Capsailer. The ones that surprise people most: a bundle holds one platform (`linux/amd64` by default, `--platform` for others), chart images that are only passed as arguments or environment variables are not detected, and the built-in registry has no TLS and no authentication.

## Documentation

Full documentation is at [docs.capsailer.dev](https://docs.capsailer.dev/). If something goes wrong, see [Troubleshooting](docs/troubleshooting.md). To build the docs locally:

```bash
pip install -r requirements.txt
mkdocs serve
```

See the [changelog](CHANGELOG.md) for what changed in each release.

## Contributing

Contributions are welcome. See [CONTRIBUTING](docs/contributing.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
