# Documentation

Aviary's documentation. The pages are the Markdown files under
[`src/content/docs`](src/content/docs): they read well in the repository,
and [Starlight](https://starlight.astro.build) builds them into a site.

| Section | For |
| --- | --- |
| [Start here](src/content/docs/start/overview.md) | Everyone: what Aviary is, how it works, and the quick start. |
| [Use](src/content/docs/use/agents.md) | People who work with agents. |
| [Operate](src/content/docs/operate/installation.md) | People who install and run Aviary on a cluster. |
| [Contribute](src/content/docs/contribute/overview.md) | People who change Aviary. |
| [Reference](src/content/docs/reference/api/overview.md) | The API, the CLI, the chart's values and the metrics. |

From the repository root, `make docs-dev` serves the site at
http://localhost:4321, and `make docs` builds it into `docs/dist`.
[Documentation](src/content/docs/contribute/documentation.md) describes how
the pages are written and checked.
