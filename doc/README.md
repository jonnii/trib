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

Edit the [homepage](src/index.md), [product tour](src/why.md),
[quickstart](src/quickstart.md) and the [release](src/releasing.md)
[pages](src/release-script.md) in `src/`.
The build reads [README.md](../README.md) and [ADAPTERS.md](../ADAPTERS.md)
and runs `go run ./apps/trib help` from the repository root. If you change a
section boundary or a cross-page link, update `pages.py` too. Keep the navigation
and the sections for `llms.txt` together in `mkdocs.yml`.

## Publishing

The site assumes the GitHub Pages path `https://jonnii.github.io/trib/`.
For another host, change `site_url` before building. To publish on GitHub,
select GitHub Actions as the Pages source. The **Publish documentation**
workflow then runs on every push to `main`, and you can also run it by hand.

## Refresh the examples

From this directory, use Go, Git, VHS 2, ffmpeg and DejaVu Sans Mono for
the terminal sessions. The dashboard capture uses Playwright with Chromium.

```sh
python3 vhs/record.py
uv run --no-project --with playwright==1.63.0 playwright install chromium
uv run --no-project --with playwright==1.63.0 python vhs/dashboard.py
```

Both scripts build the CLI from this checkout and use temporary repositories.
The terminal demos use the quickstart configuration. The queue and stage views use
sample branches and confidence tags with a local bare remote. The other
views use the dashboard's own [sample reports](../internal/server/web/components/samples.js)
at `/components/whole.html` in the same local server.
Each dashboard view is taken in light and dark, such as `queue.png` and `queue-dark.png`.
Pages link to the light one, and the site shows the one that fits.
To use a Chromium you already have, set `CHROMIUM` to its path.
Run the last command whenever the dashboard changes how it looks. `trib` doesn't check that.
Review and commit the MP4 and PNG files in `src/assets/demos/` with their sources.
