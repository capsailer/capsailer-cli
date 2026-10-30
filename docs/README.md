# Capsailer Documentation

This directory contains the documentation for Capsailer, built with [MkDocs](https://www.mkdocs.org/) and the [Material for MkDocs](https://squidfunk.github.io/mkdocs-material/) theme.

## Building the Documentation

To build the documentation:

1. Install the required dependencies:

```bash
pip install -r requirements.txt
```

2. Serve the documentation locally:

```bash
mkdocs serve
```

This will start a local server at http://localhost:8000 where you can preview the documentation.

3. Build the documentation:

```bash
mkdocs build
```

This will generate the static site in the `site` directory.

## Publishing

Pushing to `main` with changes under `docs/` runs the *Publish Documentation* workflow, which deploys the site to the `gh-pages` branch with `mkdocs gh-deploy --force`. That command replaces the whole branch, so the custom domain lives in `docs/CNAME` (`docs.capsailer.dev`) and ends up in the site root. Do not delete that file, and do not set the domain only in the GitHub Pages settings. A deploy without it removes the domain.

## Documentation Structure

- `index.md`: Home page; the problem and how Capsailer solves it
- `getting-started.md`: Five-minute walkthrough
- `user-guide/`: Installation, manifests, bundles, air-gapped deployment
- `commands/`: One page per command
- `examples.md`: Copy-paste scenarios
- `troubleshooting.md`: Error messages and fixes
- `contributing.md`: Contribution guidelines

When you change a flag or a message in the code, update the matching page. The command pages should list exactly what `capsailer <command> --help` shows.
