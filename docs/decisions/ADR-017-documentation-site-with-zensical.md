# ADR-017: A documentation site with Zensical, built from the Markdown in place

## Status

Accepted

## Date

2026-12-16

## Context

Issue [#178](https://github.com/mahauber/agentgateway-portal/issues/178) asks for the
documentation as a website on GitHub Pages, as comparable gateways have one (LiteLLM's runs on
Docusaurus, Bifrost's on the hosted service Mintlify). The site must be built from the Markdown
that already lives in the repository, so that there is one source: the README, `docs/` with the
ADRs, the chart README that helm-docs generates, `SECURITY.md` and `CHANGELOG.md`. It needs
navigation by task, search, a dark theme in the portal's purple, the WebP screenshots of
`docs/images/`, a landing page, and a link check on every pull request; versions per release only
if they come cheap. The owner asked for a look on the level of those two sites with as little
custom code as possible.

What the Markdown looks like matters more than anything else here. The pages link each other
with relative paths to `.md` files as GitHub resolves them, from the repository root (README) and
from `docs/` and `docs/decisions/`; they use tables, fenced code, one Mermaid diagram, two
`<details>` blocks and images by relative path. None of them has front matter, and each starts
with its own `#` heading. The README links a few files that are not documentation (`LICENSE`,
`AGENTS.md`, an issue form, `values.schema.json`, a SQL file and a script).

The repository pins Node through mise for the frontend. Python appears only as a tool that mise
installs with uv (`pipx:codespell`); the rules forbid Python scripts, not Python tools.

## Options

Read from each project's documentation and releases on 2026-12-16; only Zensical was installed and
tried.

| | MkDocs with Material | Zensical | Docusaurus 3.10 | Astro Starlight 0.43 |
|---|---|---|---|---|
| Existing Markdown | as it is; relative `.md` links and images resolved and checked | as MkDocs, same config model | relative `.md` links resolved; `.md` parsed as MDX unless configured, docs inside the site folder | `title` front matter required on every page; pages must live in `src/content/docs/`; no option to rewrite relative `.md` links |
| Look out of the box | cards, tabs, admonitions, code copy, light and dark | the same, in a newer variant | the LiteLLM look; a landing page is a React page | hero, cards, tabs, asides from MDX components |
| Search | built in | built in | Algolia DocSearch or a community plugin | Pagefind, built in |
| Versioning | `mike`, which commits to a `gh-pages` branch | `mike`, per its migration guide | built in, copies the docs into `versioned_docs/` per version | none built in |
| Toolchain | Python, one tool through mise and uv | Python, one tool through mise and uv; build in Rust | an npm project of its own with React | an npm project of its own with Astro |
| Maintenance | Material in maintenance mode, end of life on 2027-05-05 (release 9.8.0); MkDocs last released 1.6.1 in 2024-08 | the Material team's successor, 0.1.6 of 2026-12-08, weekly releases | active, Meta | active, Astro |

Starlight and Docusaurus give the polished look by default, but both need the Markdown moved or
copied into their content folder, and Starlight a title in front matter on every page and a rewrite
of every relative link, which is the second copy or the custom code the issue rules out.
Docusaurus' versioning keeps a full copy of the docs per version in the repository. MkDocs with
Material handles the Markdown as it is and has the look, but reaches its end of life in five months
and runs on an unmaintained MkDocs.

## Decision

The site is built with Zensical, pinned exactly in mise (`pipx:zensical`, its Python dependencies
locked by mise in `.mise/locks/pipx-zensical/`), and checked with lychee, pinned the same way.

- **One source.** `website/` holds only what the site adds: `zensical.toml`, the landing page
  `index.md` and `assets/extra.css`. `hack/docs-stage.sh` links the repository's Markdown and
  images into `website/stage` in the layout they have in the repository, the README as
  `overview.md` and the portal's icon `frontend/public/icon.svg` as `assets/icon.svg`, and writes
  an index of the ADRs; Zensical refuses a
  `docs_dir` outside the folder of its config. `stage/` and `build/` are not committed.
- **Changes to the Markdown.** The links to files that are not pages of the site became absolute
  GitHub URLs (README, `docs/superset.md`, ADR-002), and the two `<details>` blocks of the README
  carry `markdown="1"` so that their Markdown renders on the site. GitHub renders all of it as
  before. No page got front matter.
- **Look.** The `modern` variant with the portal's colours from `frontend/src/app.css` in
  `extra.css`, the system font (no web font, as in the portal), light and dark following the
  system with a toggle, the portal's own icon as logo and favicon, the GitHub repository
  with its latest release in the header, a table of contents per page, copy buttons on code,
  tabs and grid cards on the landing page, GitHub-style alerts (`> [!NOTE]`) as admonitions,
  and a frame around the screenshots.
- **Navigation by task**, in `nav`: getting started, install and upgrade (with the upgrade notes
  of `CHANGELOG.md`), configuration reference (the environment variables and the chart README
  with the values table helm-docs writes), gateway setup, budgets, alerts, Superset, scale and
  sizing, security and verification, design, decisions. Every entry is a page of its own
  ([#183](https://github.com/mahauber/agentgateway-portal/issues/183)): an entry that points to a
  section of a page marks the page's entry as the open one, not its own.
- **Checks.** `mise run docs:build` builds in strict mode, which fails on a link to a missing page
  or anchor, and lets lychee check every link and anchor of the HTML offline. CI's job `docs`
  runs it when Markdown, `website/` or the site's workflow change.
- **Deployment.** `pages.yml` builds and deploys on every push to `main` and is called by
  `release.yml` after a release is published.
- **One version.** The site shows `main`. Versions per release are not built: GitHub Pages from a
  workflow serves one artifact per deployment, so each version would have to be rebuilt from its
  tag in every deployment, and no tag before this decision has the site's configuration. The
  landing page says so, and the documentation of a release stays readable in the repository at
  its tag.

## Consequences

- Zensical is before 1.0; an upgrade can change configuration keys or the look, so a raise of its
  pin is checked with `mise run docs:build` and a look at the site, in a pull request of its own
  like any other pin.
- Building the site needs a Python environment that uv provides, about 100 MB for the tool and its
  dependencies; no Python is written for it. A build takes under a second, the site about 5 MB.
- A new page under `docs/` is built and found by the search at once, but enters the navigation only
  through `nav`; a new ADR appears in the generated index without a change.
- A link to a file that is not a page or an image of the site must be an absolute URL, or the
  check fails.
- The README is the site's overview page and stays short: quick start, the demo, the installation
  and the environment variables are pages under `docs/`, which the README links. A page under
  `docs/` links the README by its absolute GitHub URL, since the site has it as `overview.md`.
