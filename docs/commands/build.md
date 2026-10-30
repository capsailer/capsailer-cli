# build

Downloads container images and Helm charts and packs them into one bundle file. Run it on a machine with internet access.

## Usage

```bash
capsailer build [--manifest manifest.yaml] [--output capsailer-bundle.tar.gz] [options]
```

## What It Does

1. Reads and validates the manifest.
2. Pulls every image and saves it as a tar file. Four images are pulled at a time.
3. Downloads every chart from its Helm repository.
4. With `--rewrite-image-references`, changes the image names inside each chart to your registry.
5. Copies values files and the manifest into the bundle.
6. Writes everything to a `.tar.gz`.

## Options

| Option | Description |
|--------|-------------|
| `--manifest` | Path to the manifest file (default `manifest.yaml`) |
| `--output` | Bundle file to write (default `capsailer-bundle.tar.gz`) |
| `--rewrite-image-references` | Rewrite image names in the charts to use `--registry-url` |
| `--registry-url` | Registry the cluster will pull from, with an optional path (`registry.local:5000`, `harbor.example.com/nai`). Required with `--rewrite-image-references` |

## Credentials

Images are pulled with the credentials in `~/.docker/config.json`. Run `docker login <registry>` before building if an image is private. Chart repositories must be reachable without credentials.

## How Rewriting Works

The registry host in every image reference found in a chart's `values.yaml` is replaced by `--registry-url`. The repository path and tag are kept, and Docker Hub official images lose their `library/` part:

| In the chart | After rewriting (`--registry-url registry.local:5000`) |
|---|---|
| `bitnami/nginx:1.25` | `registry.local:5000/bitnami/nginx:1.25` |
| `nginx:1.25` | `registry.local:5000/nginx:1.25` |
| `quay.io/acme/proxy:2.0` | `registry.local:5000/acme/proxy:2.0` |

`capsailer push` uses the same rule, so the names in the charts and the names in the registry agree. Running `build` again on an already rewritten chart changes nothing. Values that are not image references (template expressions, chart repository URLs) are left alone.

Only the chart's top-level `values.yaml` is rewritten. If a chart hard-codes an image in a template, or you set an image in your own values file, you have to point it at your registry yourself.

## Examples

```bash
# Plain bundle
capsailer build --manifest manifest.yaml --output bundle.tar.gz

# Bundle whose charts use your registry
capsailer build --manifest manifest.yaml --output bundle.tar.gz \
  --rewrite-image-references --registry-url registry.local:5000
```

## See Also

- [Building Bundles](../user-guide/building-bundles.md)
- [init](init.md)
- [push](push.md)
