# init

Checks a manifest and prints a summary. Use it before `build` to catch mistakes early.

## Usage

```bash
capsailer init [--manifest manifest.yaml]
```

## What It Checks

- The file is valid YAML.
- There is at least one image or chart.
- No image entry is empty.
- Every chart has a `name`, a `repo` and a `version`.
- Every `valuesFile` exists.

`init` works offline. It does not check that an image or chart exists. `build` does that.

It also prints a reminder about [`--rewrite-image-references`](build.md) when your manifest has charts. It does not look inside the charts: `build` does that and reports images the charts use that the manifest lacks (see [Chart Images](build.md#chart-images)).

## Options

| Option | Description |
|--------|-------------|
| `--manifest` | Path to the manifest file (default `manifest.yaml`) |

## Example

```bash
capsailer init --manifest manifest.yaml
```

```
Manifest is valid. Found 1 images and 1 charts.
```

`init` does not change the manifest.

## See Also

- [Creating Manifests](../user-guide/creating-manifests.md)
- [build](build.md)
