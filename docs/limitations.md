# Limitations

Know these before you rely on Capsailer. Each item says what to do instead.

## Images

**A bundle holds one platform.** `build` downloads `linux/amd64` by default, whatever machine you build on. Use `--platform linux/arm64` for ARM nodes. A bundle cannot hold several architectures at once, so a cluster that mixes them needs one bundle per architecture, each pushed to its own registry or path. See [Platform](commands/build.md#platform).

**Capsailer bundles the images you list.** `build` renders each chart and warns about images the charts use that the manifest lacks, and `--chart-images=add` adds them for you. See [Chart Images](commands/build.md#chart-images). The check only finds what a chart renders as an `image:` field, so images passed as arguments or environment variables, and images an operator starts later, still have to be listed by hand.

**Private images need a Docker login on the build machine.** `build` reads `~/.docker/config.json`. There are no `--username` or `--password` options on `build`; only charts have per-chart credentials in the manifest.

## Charts

**Chart logins are basic authentication.** `build` downloads charts from classic Helm repositories and OCI registries, with a user name and password (`username` and `passwordEnv` in the manifest, `helm repo add --username`, `helm registry login` or `docker login`). Other schemes, such as tokens from an identity provider, work only where the registry accepts them as a password or where a Docker credential helper supplies them for OCI registries. Chart signatures (`.prov` files) are not checked or carried into the bundle.

**Dependencies are not downloaded for you.** A chart is taken as the repository serves it. Subcharts must already be packed inside it, which is the case for charts built with `helm package`.

**Chart image detection depends on rendering.** Charts are rendered offline with the values file from the manifest. A template that cannot render without values you only set at install time is skipped (with a warning), and subcharts that are not packed inside the chart cannot be inspected. Resources that run for `helm test` are not counted. Charts are rendered for Kubernetes 1.31, so a chart that switches images by cluster version may differ on your cluster.

**Image rewriting is limited to the chart's top-level `values.yaml`.** These are not rewritten:

- images hard-coded in a template
- defaults that exist only in a subchart's own `values.yaml`
- images in your own values files and in custom resources (for example operator CRs)

Run `helm template` on the rewritten chart and check that every `image:` points to your registry. See [Rewriting image references](user-guide/air-gapped-deployment.md#rewriting-image-references).

**Rewriting normalizes `values.yaml`.** The file is parsed and written back, so comments are dropped and keys are sorted. The values themselves are unchanged.

**Charts are only published to the built-in ChartMuseum.** With `--external-registry`, images are pushed but charts stay in the bundle. Install them from the extracted `.tgz`. See [push](commands/push.md).

## The Built-In Registry

`capsailer registry` is meant for getting started and for clusters that have nothing else. It is deliberately simple:

- **No TLS and no authentication.** Anyone who can reach the service can read and overwrite images. The service is `ClusterIP`, so it is only reachable from inside the cluster, but every workload in the cluster can use it. For production use a hardened registry such as Harbor, and push to it with `--external-registry`.
- **Nodes must be allowed to pull over HTTP.** Configure the container runtime on every node to accept the registry as insecure. See [Pulling from the registry](commands/registry.md#pulling-from-the-registry).
- **One replica, default storage class, two 10Gi volumes.** There is no option to change the size or the storage class. Edit the resources with `kubectl` afterwards if you need to.

## Commands

- `push --dry-run` works with `--bundle` only, not with `--image`.
- `push --image` needs a running local Docker daemon.
- `verify` finds charts' images by rendering them, so it has the same limits as chart image detection. It compares names, not content: a tag that exists but points to a different image is not noticed. The built-in registry has no address outside the cluster, so forward its port first.
- `unpack` writes into the current directory and overwrites files with the same name.
- `registry` and pushes to the built-in registry need `kubectl`. `registry` in a cluster without internet access also needs `docker` if it should load `registry:2` from a bundle, and that only helps single-node clusters such as kind or minikube.
