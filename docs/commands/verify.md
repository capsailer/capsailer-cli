# verify

Checks that a registry holds every image a bundle needs. Run it after [`push`](push.md), or as a gate in a pipeline before you install anything.

## Usage

```bash
capsailer verify --bundle bundle.tar.gz --external-registry registry.example.com:5000 [options]
```

## What It Checks

1. Every image in the bundle's `images/` folder, under the name `push` gave it.
2. Every image the bundle's Helm charts use. The charts are rendered offline (as `helm template` does), with the values file from the manifest, and each image they ask for must exist in the registry.

Each image is looked up with a lightweight request (a manifest `HEAD`), so nothing is downloaded.

If a chart was rewritten with `--rewrite-image-references`, its image names already point at your registry and are checked as they are. Otherwise the names are mapped to the registry with the same rule `push` uses.

The second check is what catches the common mistake: the chart asks for an image that was never put in the manifest, so it was never bundled or pushed.

## Output

```
Verifying bundle.tar.gz against registry.example.com:5000...
  ok       registry.example.com:5000/registry:2
  MISSING  registry.example.com:5000/nginx:1.16.0  (chart: hello-world-0.1.0; not in the bundle)

1 of 2 image(s) are not confirmed in the registry: 1 missing.
Images that only a chart uses are not in the bundle: add them to the manifest, or build with --chart-images=add.
verification failed: 1 missing
```

| Line | Meaning |
|------|---------|
| `ok` | The image is in the registry |
| `MISSING` | The registry answered that the image does not exist. The text in brackets says why it is expected: a tar in the bundle, a chart, or both. `not in the bundle` means only a chart asks for it |
| `ERROR` | The registry could not be asked, for example because it is unreachable or refused the credentials. The reason follows |

The command exits with `0` when every image is found and `1` otherwise, so it works as a pipeline step.

## Options

| Option | Description |
|--------|-------------|
| `--bundle` | Capsailer bundle (`.tar.gz` or unpacked directory) or a `docker save` archive. Required |
| `--external-registry` | Registry to check, for example `harbor.example.com:5000`. Required |
| `--username` | Username for the registry |
| `--password` | Password. Visible in the process list; prefer `--password-stdin` |
| `--password-stdin` | Read the password from standard input. The `CAPSAILER_PASSWORD` environment variable is also honored |
| `--target-prefix` | Repository path the images were pushed under. Use the value you gave `push` |
| `--keep-source-registry` | The images were pushed with `--keep-source-registry` |
| `--skip-tls-verify` | Skip TLS certificate verification |
| `--plain-http` | Contact the registry over HTTP |
| `--skip-charts` | Check only the images the bundle carries, not the images its charts use |
| `--jobs` | Number of images checked at the same time (default `4`) |

Without `--username`, credentials come from `~/.docker/config.json`, as for `push`.

`--target-prefix` and `--keep-source-registry` must match what you used for `push`. Otherwise the images are looked up under other names and reported as missing.

## Examples

```bash
# After a push to a registry you already run
capsailer verify --bundle bundle.tar.gz --external-registry harbor.example.com:5000 \
  --username robot --password-stdin < password.txt

# Images were pushed below a path
capsailer verify --bundle bundle.tar.gz --external-registry harbor.example.com --target-prefix airgap

# The built-in registry: forward its port first
kubectl -n capsailer-registry port-forward svc/registry 5000:5000 &
capsailer verify --bundle bundle.tar.gz --external-registry localhost:5000 --plain-http

# Only the images the bundle carries
capsailer verify --bundle bundle.tar.gz --external-registry localhost:5000 --skip-charts
```

## In a Pipeline

```bash
capsailer push   --bundle bundle.tar.gz --external-registry "$REGISTRY" --username "$USER" --password-stdin <<<"$PASS"
capsailer verify --bundle bundle.tar.gz --external-registry "$REGISTRY" --username "$USER" --password-stdin <<<"$PASS" \
  || { echo "images are missing, not installing"; exit 1; }
helm install ...
```

## Limits

- Images are found by rendering the charts. Images that a chart passes only as an argument or an environment variable, or that an operator starts later, are not found. See [Limitations](../limitations.md#charts).
- Chart images are compared with the registry by name. A tag that exists but points to different content is not detected.
- The built-in registry has no address outside the cluster, so forward its port as shown above.

## See Also

- [push](push.md)
- [build](build.md#chart-images)
