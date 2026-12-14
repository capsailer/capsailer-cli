# Changelog

## 0.8.0 - 2026-12-14

### Added

- `build` downloads charts from **OCI registries** (`repo: oci://registry.example.com/charts`) and from **private chart repositories**. A chart takes `username` and `passwordEnv` (the name of an environment variable, so the password stays out of the manifest), `caFile` and `insecureSkipTLSVerify`. Without them, a repository added with `helm repo add --username`, `helm registry login` or `docker login` supplies the login.
- Errors from chart downloads say what to do: log in, set `caFile`, or check the user's access.

### Changed

- The manifest rejects a chart `repo` that does not start with `https://`, `http://` or `oci://`.

### Security

- Updated Go to 1.26.12, `golang.org/x/net` to 0.64.0, `github.com/klauspost/compress` to 1.20.2 and OpenTelemetry to 1.47.0. This fixes the vulnerabilities `govulncheck` reported (GO-2026-6865, GO-2026-6974, GO-2026-7049, GO-2026-7051, GO-2026-7052, GO-2026-6859).

## 0.7.0 - 2026-11-02

### Added

- `build` finds the images the charts use. It renders every chart offline, with the manifest's `valuesFile`, and lists images the manifest does not contain. `--chart-images` chooses what happens: `warn` (default), `add` (download them into the bundle), `error` (fail the build) or `off`.
- `capsailer verify` checks that a registry holds every image of a bundle, and every image its charts use. It lists the missing ones and exits non-zero, so it can gate a pipeline. It takes the same registry, credential, `--target-prefix` and `--plain-http` options as `push`.

### Changed

- `build` now downloads the charts before the images, so the chart check can run first.
- `init` no longer guesses missing images from chart names; `build` does the real check.

## 0.6.0 - 2026-11-02

### Added

- `push` shows progress: a live status line in a terminal (overall bar, data processed, speed, elapsed time, current images), and `[n/total]` lines with a periodic update for long uploads in logs and CI.

## 0.5.1 - 2026-10-30

### Fixed

- `capsailer --version` showed "built unknown" in release binaries. The build time is now set.

## 0.5.0 - 2026-10-30

### Added

- `build --platform` selects the image platform (default `linux/amd64`, for example `linux/arm64`). Images built for a different single architecture are rejected at build time.

## 0.4.0 - 2026-10-30

### Added

- `push --plain-http` to contact a registry over HTTP.
- `push --password-stdin` and the `CAPSAILER_PASSWORD` environment variable, so the password stays out of the process list and shell history. `--password` still works and prints a warning.
- `push --jobs N` to push several images at once.
- `push` accepts gzip-compressed `docker save` archives.
- `capsailer --version` prints the version and build time set at build time.
- Troubleshooting and limitations pages, a changelog and a working example manifest.

### Changed

- **`push --image` keeps the full repository path** and reads the image from the local Docker daemon through its API. Before, `nutanix/nai-api:v2` was pushed as `<registry>/nai-api:v2`; now it is `<registry>/nutanix/nai-api:v2`. This matches bundle pushes. The `docker` command is no longer used, and `docker login` is no longer run.
- `build --rewrite-image-references` and `push` use one naming rule, so the names in rewritten charts are the names that exist in the registry. Before, rewriting kept only the last path segment (`bitnami/nginx` became `<registry>/nginx`), while `push` kept the full path.
- Runtime errors no longer print the usage text.
- A failed push reports each failure once. Before, the same error message was printed up to three times.
- CI fails on unformatted code, and runs staticcheck and govulncheck.

### Fixed

- `unpack` and `push` refuse bundle entries that would be written outside the target directory.
- Chart image rewriting no longer shells out to `tar`.

## 0.3.0

### Added

- `push --bundle` accepts a plain `docker save` archive, including archives with several images and short names such as `nutanix/nai-api:v2.8.1`. Every `RepoTag` is rewritten to a fully qualified name on the target registry.
- `push --dry-run`, `--target-prefix`, `--keep-source-registry` and `--skip-tls-verify`.
- Registry paths in `--external-registry` (for example `harbor.test.com:5000/nai`).

### Changed

- Go 1.26, updated dependencies and GitHub Actions.
- Removed unused code.
