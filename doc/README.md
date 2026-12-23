# Building the docs

Install Go (see [mise.toml](../mise.toml)) and [uv](https://docs.astral.sh/uv/).
From this directory, run the preview server and open the URL it prints.

```sh
uv run --locked mkdocs serve
```

Build the static site in `_site/` with the same strict validation used for publication.

```sh
uv run --locked mkdocs build --strict
```

Edit the [homepage](src/index.md) and [quickstart](src/quickstart.md) in `src/`.
The build reads [README.md](../README.md) and [ADAPTERS.md](../ADAPTERS.md)
and runs `go run ./apps/trib help` from the repository root. If you change a
section boundary or a cross-page link, update `pages.py` too. Keep the navigation
and the sections for `llms.txt` together in `mkdocs.yml`.

## Publishing

The site assumes the GitHub Pages path `https://jonnii.github.io/trib/`.
For another host, change `site_url` before building. To publish on GitHub,
select GitHub Actions as the Pages source and run **Publish documentation**
on `main`. The workflow only runs on manual dispatch.
