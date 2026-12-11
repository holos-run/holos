# Holos CLI docs for Hugo

<!-- cspell:ignore Docsy errorf goldmark testscripts docsite relref -->

This directory holds the documentation of the `holos` command line tool as Hugo
markdown.  holos.run publishes it under the [docsite contract], whose source is
[docs/contract.md] in holos-run/holos.run.  The Docusaurus site in
`doc/website` is frozen: its pages in `doc/md` and `doc/website/versioned_docs`
are no longer generated or fixed.  Make every docs change here.

This `README.md` is a repository file.  `_index.md` is the section page of the
docs, and says `docsite: true`, which publishes every page below it.

## Where pages publish

holos.run puts this directory at `/docs/holos/`.  A page's path below
`doc/hugo` is its URL below `/docs/holos/`, so
`v1beta1/tutorial/hello-holos.md` is `/docs/holos/v1beta1/tutorial/hello-holos/`.

| Directory   | API version | Served at                |
|-------------|-------------|--------------------------|
| `v1beta1/`  | v1beta1     | `/docs/holos/v1beta1/`   |
| `v1alpha6/` | v1alpha6    | `/docs/holos/v1alpha6/`  |
| `v1alpha5/` | v1alpha5    | `/docs/holos/v1alpha5/`  |

v1beta1 is the current API.  Its directory holds `_index.md`, `upgrade.md`,
`tutorial/`, `topics/`, `codemap/` and the generated `api/`.  The older
versions hold `tutorial/`, `topics/`, `glossary.md`, `api/` and `support.md`.
The pages in `common/` of v1alpha5 and v1alpha6 say `docsite: false`: the
GitOps and Clusters topics include their text inline, and nothing links them.
The release notes of each holos release are in `doc/releases/`, outside the
Hugo tree.

Front matter holds `title`, `linkTitle` where the sidebar label is shorter,
`description` and `weight`, which orders the sidebar.  It must not set `url`,
`slug`, `permalink` or `aliases`.

## Links

- Link between pages with `relref` and a path relative to the page, such as
  `{{< relref "../api/core.md#type-taskset" >}}`.  The check and the site
  resolve it from the page's directory, and a broken one fails both.
- A link to another source on holos.run is a full URL, such as
  `https://holos.run/docs/distro/glossary/`.
- Raw HTML, such as a link in a Mermaid diagram or a code map page, takes a
  site path, such as `/docs/holos/v1beta1/api/core/`, never a relative one.

## The tutorial tests

The tutorial tests run the commands each tutorial shows and write what they
print beside the page.  They run holos built from this module, and need
`helm`, `tree` and network access.

- `tutorial/*_test.go` run the testscripts in `tutorial/_<tutorial>/examples/`.
- Each script writes its files to `tutorial/_<tutorial>/script-<name>/`, and
  the page reads them with the `readfile` shortcode.
- `HOLOS_UPDATE_SCRIPTS=1` rewrites those files from what the scripts print.
  The v1beta1 scripts leave out the durations holos prints, so a second run
  changes nothing.

`api/core.md` and `api/author.md` are written by `hack/gendoc` from the Go
packages in `api/core/<version>` and `api/author/<version>`.  Do not edit them.

## Shortcodes

The pages use these shortcodes and define none.  The site provides them.

| Shortcode | Use |
|-----------|-----|
| `tabpane`, `tab` | Tabs.  Every pane is `{{< tabpane text=true persist="disabled" >}}` and every tab `{{% tab header="..." %}}`, so a tab holds markdown. |
| `alert` | `{{% alert title="Note" color="info" %}}`.  Note is `info`, Tip `success`, Important `primary`, Warning `warning`. |
| `readfile` | A file the tutorial tests write, shown as code: `{{< readfile file="_hello-holos/script-02-hello-holos/tree.txt" code="true" lang="text" >}}`.  `file` is relative to the page's directory, and `highlight="linenos=inline"` adds line numbers. |
| `youtube` | An embedded video. |
| `relref` | A link to another page, see Links. |

## Checking and regenerating

```bash
# Check the docs against the contract
go tool docsite check doc/hugo

# API reference, for every version (needs gomarkdoc: make go-deps)
go generate ./api/...

# Run the tutorials
go test ./doc/hugo/...

# Run the tutorials and rewrite their output files
make update-docs
```

CI runs the tutorial tests with the other tests, and the check in the
`docsite` job of `.github/workflows/test.yaml`.

## Publishing

A release publishes the docs.  holos.run publishes the highest `vX.Y.Z` tag
of holos-run/holos, and follows within a day of the release, after a
maintainer merges the pull request that moves its pin.

[docsite contract]: https://holos.run/docs/contract/
[docs/contract.md]: https://github.com/holos-run/holos.run/blob/main/docs/contract.md
