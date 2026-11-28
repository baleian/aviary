---
title: Documentation
description: How these pages are written, checked and built.
---

The documentation is in `docs/`. Its pages are Markdown files, and
[Starlight](https://starlight.astro.build) builds them into a site.

```sh
make docs-dev   # serve the site from its source at http://localhost:4321
make docs       # build the site into docs/dist
```

## Pages

A page is a file under `docs/src/content/docs`, served at the file's path
without its extension. The page starts with its title and description, and
the text follows without a heading of its own:

```md
---
title: Sessions and turns
description: How a conversation with an agent runs.
---

A session is one conversation with an agent.
```

Each directory is a section of the site:

| Directory | For |
| --- | --- |
| `start/` | Everyone: what Aviary is, how it works, and the quick start. |
| `use/` | People who work with agents: the web UI, and how each part of a project behaves. |
| `operate/` | People who install and run Aviary on a cluster. |
| `contribute/` | People who change Aviary. |
| `reference/` | The API, the chart's values and the metrics. |

The sidebar lists the pages in `docs/astro.config.mjs`. Add a new page
there.

## Links and pictures

Pages link to each other by the relative paths of their files, with a
heading's anchor where it helps:

```md
See [Roles](../use/projects.md#roles).
```

These links also work when the files are read in the repository, and the
build turns them into the pages' addresses. A link to a page or a heading
that does not exist fails the build.

Pictures are in `docs/src/assets` and are linked by their relative paths as
well: screenshots in `screens/`, and diagrams, as SVG files, in
`diagrams/`. Each diagram has light and dark colors and follows the page's
theme.

## Writing

- A change to what Aviary does changes its documentation in the same
  commit.
- Each fact lives on one page, and other pages link to it. What a value, a
  request or a metric is belongs in the reference; how to reach a goal with
  them belongs in the other sections.
- Pages are plain Markdown, without components, so that they also read well
  as files. The home page, `index.mdx`, is the only exception.

## Checks

`make test` builds the site, which checks the links. It also compares the
requests and the metrics that the reference names with the Supervisor's, so
a new request or metric fails it until a page has it.

`make lint` checks the formatting of the site's configuration and styles;
`npm run format` in `docs/` fixes it. The pages are not formatted by a tool,
so that each table row stays on one line.
