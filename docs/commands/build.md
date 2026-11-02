# build

Downloads container images and Helm charts and packs them into one bundle file. Run it on a machine with internet access.

## Usage

```bash
capsailer build [--manifest manifest.yaml] [--output capsailer-bundle.tar.gz] [options]
```

## What It Does

1. Reads and validates the manifest.
2. Downloads every chart from its Helm repository or OCI registry.
3. Renders each chart and compares the images it uses with the manifest. See [Chart Images](#chart-images).
4. Pulls every image and saves it as a tar file. Four images are pulled at a time.
5. With `--rewrite-image-references`, changes the image names inside each chart to your registry.
6. Copies values files and the manifest into the bundle.
7. Writes everything to a `.tar.gz`.

## Options

| Option | Description |
|--------|-------------|
| `--manifest` | Path to the manifest file (default `manifest.yaml`) |
| `--output` | Bundle file to write (default `capsailer-bundle.tar.gz`) |
| `--rewrite-image-references` | Rewrite image names in the charts to use `--registry-url` |
| `--chart-images` | What to do with images the charts use but the manifest does not list: `warn` (default), `add`, `error` or `off`. See [Chart Images](#chart-images) |
| `--platform` | Platform of the images to download, as `os/arch[/variant]` (default `linux/amd64`). For example `linux/arm64` |
| `--registry-url` | Registry the cluster will pull from, with an optional path (`registry.local:5000`, `harbor.example.com/nai`). Required with `--rewrite-image-references` |

## Chart Images

A chart only works offline if every image it starts is in the bundle. A missing one is easy to overlook: the chart installs, and only the pods fail later with `ImagePullBackOff`.

To catch this, `build` renders each chart offline, the way `helm template` does, with the values file from the manifest. It then compares the images it found with the `images` list:

```
Checking which images the charts use...
  hello-world 0.1.0: 1 image(s)

Warning: 1 image(s) used by the charts are not in the manifest, so the bundle will not contain them:
  - nginx:1.16.0 (used by hello-world 0.1.0)
Add them to the manifest, or build with --chart-images=add to include them automatically.
```

`--chart-images` decides what happens next:

| Value | Behavior |
|-------|----------|
| `warn` | List the missing images and carry on. This is the default |
| `add` | Download the missing images and put them in the bundle as well |
| `error` | Fail the build and list the missing images. Use this in CI |
| `off` | Do not render the charts |

`nginx:1.16.0` and `docker.io/library/nginx:1.16.0` count as the same image. With `add`, an image that a chart pins by digest (`repo@sha256:...`) is skipped with a message, because an image saved under a digest has no tag to push it under. List such an image in the manifest with a tag.

The manifest copy in the bundle is not changed by `add`; the extra images are in the bundle's `images/` folder like the others.

What is checked and what is not:

- Images in containers, init containers and ephemeral containers of every workload, including subcharts that are packed inside the chart, and custom resources that use an `image:` field.
- Resources that only run for `helm test`, and ConfigMaps and Secrets, are ignored.
- A template that cannot be rendered without extra values (for example one that needs a value you set at install time) is skipped with a warning, and the other templates are still checked. Put those values in the manifest's `valuesFile` to include that template.
- Images that a chart passes only as an argument or an environment variable, or that an operator starts later, are not found.

After a push, [`verify`](verify.md) runs the same check against the registry.

## Platform

A bundle holds one platform. By default that is `linux/amd64`, whatever machine you build on. For ARM nodes use `--platform linux/arm64`:

```bash
capsailer build --manifest manifest.yaml --output bundle-arm64.tar.gz --platform linux/arm64
```

For images that publish several architectures, the matching one is downloaded. An image that is built for a single, different architecture is rejected with a message such as `image is built for linux/arm64, not linux/amd64`, so you find out at build time and not when the pod fails.

If your cluster mixes architectures, build one bundle per architecture. Pushed names do not include the architecture, so push each bundle to its own registry, or give each its own path so they do not overwrite each other:

```bash
capsailer build --manifest manifest.yaml --output amd64.tar.gz --platform linux/amd64 \
  --rewrite-image-references --registry-url registry.example.com/amd64
capsailer build --manifest manifest.yaml --output arm64.tar.gz --platform linux/arm64 \
  --rewrite-image-references --registry-url registry.example.com/arm64
```

Each bundle's charts then point at the path that holds the right architecture.

## Credentials

Images are pulled with the credentials in `~/.docker/config.json`. Run `docker login <registry>` before building if an image is private.

Charts can come from classic Helm repositories and from OCI registries (`repo: oci://...`). For a private one, set `username` and `passwordEnv` (the name of an environment variable with the password) on the chart in the manifest. Without them, Capsailer uses a repository added with `helm repo add --username`, or a login from `helm registry login` or `docker login`. See [Private Charts](../user-guide/creating-manifests.md#private-charts).

## How Rewriting Works

The registry host in every image reference found in a chart's `values.yaml` is replaced by `--registry-url`. The repository path and tag are kept, and Docker Hub official images lose their `library/` part:

| In the chart | After rewriting (`--registry-url registry.local:5000`) |
|---|---|
| `bitnami/nginx:1.25` | `registry.local:5000/bitnami/nginx:1.25` |
| `nginx:1.25` | `registry.local:5000/nginx:1.25` |
| `quay.io/acme/proxy:2.0` | `registry.local:5000/acme/proxy:2.0` |

`capsailer push` uses the same rule, so the names in the charts and the names in the registry agree. Running `build` again on an already rewritten chart changes nothing. Values that are not image references (template expressions, chart repository URLs) are left alone.

Only the chart's top-level `values.yaml` is rewritten. These are **not** rewritten, so you have to point them at your registry yourself (`verify` reports the ones that do not exist in your registry):

- images hard-coded in a template
- defaults that exist only in a subchart's own `values.yaml`
- images in your own values files and in custom resources

Render the rewritten chart with `helm template` and check every `image:` line. The rewrite also normalizes `values.yaml`: comments are dropped and keys are sorted.

See [Limitations](../limitations.md).

## Examples

```bash
# Plain bundle
capsailer build --manifest manifest.yaml --output bundle.tar.gz

# Fail the build if a chart uses an image the manifest does not list
capsailer build --manifest manifest.yaml --output bundle.tar.gz --chart-images=error

# Add the images the charts need to the bundle automatically
capsailer build --manifest manifest.yaml --output bundle.tar.gz --chart-images=add

# Bundle for ARM nodes
capsailer build --manifest manifest.yaml --output bundle-arm64.tar.gz --platform linux/arm64

# Bundle whose charts use your registry
capsailer build --manifest manifest.yaml --output bundle.tar.gz \
  --rewrite-image-references --registry-url registry.local:5000
```

## See Also

- [Building Bundles](../user-guide/building-bundles.md)
- [init](init.md)
- [push](push.md)
- [verify](verify.md)
