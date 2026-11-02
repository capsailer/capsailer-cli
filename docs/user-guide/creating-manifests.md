# Creating Manifests

A manifest is a YAML file that lists the container images and Helm charts you want in your bundle. It is the only input `capsailer build` needs.

## Manifest Structure

```yaml
images:
  - nginx:1.16.0
  - quay.io/prometheus/node-exporter:v1.8.2

charts:
  - name: hello-world
    repo: https://helm.github.io/examples
    version: 0.1.0
    valuesFile: hello-values.yaml   # optional

  - name: web                       # a chart in an OCI registry, behind a login
    repo: oci://registry.example.com/charts
    version: 2.3.0
    username: robot
    passwordEnv: CHART_PASSWORD
```

A manifest needs at least one image or one chart. The default file name is `manifest.yaml`; use `--manifest` to pick another.

## Images Section

`images` is a list of images in the usual `repository:tag` form. Docker Hub is assumed when no registry is given.

```yaml
images:
  - nginx:1.25.0                       # Docker Hub official image
  - grafana/grafana:10.4.2             # Docker Hub with namespace
  - quay.io/prometheus/prometheus:v2.53.0
  - registry.example.com/team/app:1.4  # private registry (needs docker login)
```

## Charts Section

`charts` is a list of Helm charts. They can come from a classic Helm repository (an `index.yaml` served over HTTP or HTTPS) or from an OCI registry. Each entry needs:

- `name`: the chart name
- `repo`: the repository. An `https://` (or `http://`) URL for a classic repository, or an `oci://` path for an OCI registry
- `version`: the exact chart version

Optionally:

- `valuesFile`: path to a values file to include in the bundle (see [Values Files](#values-files))
- `username` and `passwordEnv`: log in to the repository (see [Private Charts](#private-charts))
- `caFile`: a PEM file with the certificate authority of a repository whose certificate your machine does not trust
- `insecureSkipTLSVerify`: set to `true` to skip certificate verification (not recommended)

### OCI Charts

For an OCI registry, `repo` is the registry path and the chart name is added to it, as Helm does. This entry downloads `registry.example.com/charts/web:2.3.0`:

```yaml
  - name: web
    repo: oci://registry.example.com/charts
    version: 2.3.0
```

A version with build metadata (`1.0.0+build.5`) is looked up under the tag `1.0.0_build.5`, which is how Helm stores it.

### Private Charts

Credentials never go into the manifest. `username` names the user and `passwordEnv` names an environment variable that holds the password:

```yaml
charts:
  - name: web
    repo: https://charts.example.com
    version: 2.3.0
    username: robot
    passwordEnv: CHART_PASSWORD
```

```bash
export CHART_PASSWORD='...'
capsailer build --manifest manifest.yaml
```

If you leave out `username`, Capsailer looks for a login you already have:

| Repository | Where the login comes from |
|------------|---------------------------|
| `https://` | The repository you added with `helm repo add --username ... --password ...` under the same URL (the file `helm env HELM_REPOSITORY_CONFIG` shows). Its CA and client certificate settings are used too |
| `oci://` | `docker login` (`~/.docker/config.json`) or `helm registry login` (the file `helm env HELM_REGISTRY_CONFIG` shows) |

Credentials for a classic repository are only sent to the repository's own host. If its index points to chart files on another host, that host gets no login. The password is not printed.

The manifest is copied into the bundle, so the user name and the variable name end up there, but not the password.

## Finding the Images a Chart Needs

Capsailer downloads the images and charts you list. If an image a chart starts is missing from the bundle, the chart installs but its pods cannot pull the image.

You do not have to find them all by hand. `capsailer build` renders every chart (offline, with the manifest's `valuesFile`) and tells you which images the charts use that the manifest does not list:

```
Warning: 1 image(s) used by the charts are not in the manifest, so the bundle will not contain them:
  - nginx:1.16.0 (used by hello-world 0.1.0)
```

Add them to the `images` list, or build with `--chart-images=add` to have them added to the bundle. Use `--chart-images=error` in CI to fail the build instead. See [Chart Images](../commands/build.md#chart-images).

To see the images yourself, render a chart on the connected machine:

```bash
helm repo add examples https://helm.github.io/examples
helm template my-hello examples/hello-world --version 0.1.0 | grep "image:"
#   image: "nginx:1.16.0"
```

Add every image you see to the `images` list. Use `-f your-values.yaml` when you render, so images that depend on your settings are included. Charts with optional components (metrics exporters, init containers) only show those images when the component is enabled.

## Tips

- **Pin tags.** Write `nginx:1.25.0`, not `nginx` or `nginx:latest`. A pinned tag gives you the same bundle every time.
- **Architecture.** Images are downloaded for `linux/amd64` unless you pass `build --platform`. See [Platform](../commands/build.md#platform).
- **Private images.** `build` reads credentials from `~/.docker/config.json`. Run `docker login <registry>` first. Charts use the login from the manifest or from `helm repo add`, `helm registry login` and `docker login` (see [Private Charts](#private-charts)).
- **Check Docker Hub namespaces.** Some publishers move images. For example, Bitnami images that used to live under `bitnami/` now live under `bitnamilegacy/`, so older Bitnami chart versions point at images that no longer exist. Render the chart and try the images before you build.

## Values Files

`valuesFile` copies the file into the bundle next to the chart. It is not applied automatically. Pass it to Helm yourself when you install. `build` and `verify` do use it when they work out which images the chart needs, so images that depend on your settings are included:

```bash
helm install my-hello charts/hello-world-0.1.0.tgz -f hello-values.yaml
```

## Validating a Manifest

Before building a bundle, you can validate your manifest file using the `init` command:

```bash
capsailer init --manifest manifest.yaml
```

This checks that the manifest is valid YAML, has at least one image or chart, that every chart has a `name`, `repo` and `version`, and that each `valuesFile` exists. It does not contact the network, so it does not prove an image or chart exists. `build` finds that out. 