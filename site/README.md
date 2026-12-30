# The website

[mothlog.intake.es](https://mothlog.intake.es): the home page, two landing pages and the documentation. A small Go program turns it into plain HTML and CSS, without a framework or a JavaScript build.

The documentation is not written here. It comes from the [README](../README.md) and from [docs/](../docs), so a change there is a change on the website.

```sh
cd site
go run . -serve 127.0.0.1:4700   # build into dist/ and look at it
go test ./...                    # every link and anchor, titles, descriptions, sitemap
```

Changes show after running it again.

| Where | What |
|---|---|
| `pages.go` | the pages, the order of the guides, and the title and description of each for search engines |
| `templates/` | the HTML of the pages with their own design, and `doc.html`, the one of the guides |
| `content/` | long pieces of code shown on a page |
| `static/` | styles, fonts, screenshots and the images for sharing. Those in a folder are served under `/assets/` with a hash in their name; those in the root keep it |
| `docs.go` | Markdown to HTML: links between guides, the same anchors as GitHub, code colors |

A new guide in `docs/` shows up by itself, at the end of the menu. To give it its place, its title and its description, add it to `guides` in `pages.go`.

The website describes the latest release, not `main`: it is published with `-src` pointing to a checkout of the latest tag, so nobody reads about something they can't install yet.

Screenshots are taken from a local Mothlog with made-up data, at twice their size, in light and dark, and on a phone: `<name>-light.webp`, `<name>-dark.webp`, `<name>-m-light.webp` and `<name>-m-dark.webp`.

The fonts, [Besley](https://github.com/indestructible-type/Besley), [Public Sans](https://github.com/uswds/public-sans) and [Commit Mono](https://github.com/eigilnikolajsen/commit-mono), are under the SIL Open Font License, next to them in `static/fonts/`.
