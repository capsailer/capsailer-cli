# Command Reference

| Command | Description |
|---------|-------------|
| [`init`](init.md) | Check a manifest and show a summary |
| [`build`](build.md) | Download images and charts into a bundle |
| [`registry`](registry.md) | Deploy a registry and ChartMuseum in Kubernetes |
| [`push`](push.md) | Push images (and charts, for the built-in registry) |
| [`verify`](verify.md) | Check that a registry holds every image a bundle needs |
| [`unpack`](unpack.md) | Extract a bundle into the current directory |

## Typical Workflow

On a connected machine:

1. `init` to check your manifest
2. `build` to create the bundle. It warns about images the charts use that are not in the manifest.

In the air-gapped environment, either:

- **Registry you already have**: `push --external-registry <host>`, then `helm install` from the charts in the bundle (`unpack` extracts them).
- **Registry deployed by Capsailer**: `registry`, then `push --namespace <ns>`. Charts are published to ChartMuseum as well.

Afterwards, `verify` confirms that the registry holds every image the bundle and its charts need.

## Flags

Every command accepts:

| Flag | Description |
|------|-------------|
| `-h`, `--help` | Show help for the command |

The root command also accepts `-v`, `--version`.

Other flags belong to individual commands. `--kubeconfig` and `--namespace` exist on `registry` and `push` only. Run `capsailer <command> --help` to see exactly what a command accepts.

## Exit Codes

All commands exit with `0` on success and `1` on any error. `verify` also exits with `1` when an image is missing. The error message is printed to standard output.

## Shell Completion

```bash
capsailer completion bash > /etc/bash_completion.d/capsailer    # or zsh, fish, powershell
```
