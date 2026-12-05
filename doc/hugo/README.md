# Holos CLI docs for Hugo

<!-- cspell:ignore distro Docsy errorf goldmark testscripts -->

This directory holds the documentation of the `holos` command line tool as Hugo
markdown for a [Docsy] site.  holos.run is built from holos-run/distro, whose
`site/` mounts these pages.  The Docusaurus site in `doc/website` is frozen:
its pages in `doc/md` and `doc/website/versioned_docs` are no longer generated
or fixed.  Make every docs change here.

| Directory   | API version | Served at        |
|-------------|-------------|------------------|
| `v1alpha6/` | v1alpha6    | `/docs/v1alpha6/` |
| `v1alpha5/` | v1alpha5    | `/docs/v1alpha5/` |
| `v1beta1/`  | v1beta1     | not mounted yet  |

`v1beta1/` holds its root page `_index.md`, the upgrade guide `upgrade.md`
and the generated API reference.  No site mounts it yet.  The release notes
of each holos release are in `doc/releases/`, outside the Hugo tree.

## Layout

Each version directory is the root of its docs: `_index.md`, then
`tutorial/`, `topics/`, `glossary.md`, `api/` and `support.md`.  A page's path
below the version directory is its URL below `/docs/<version>/`, so
`v1alpha6/tutorial/hello-holos.md` is `/docs/v1alpha6/tutorial/hello-holos/`.
Front matter holds `title`, `linkTitle` where the sidebar label is shorter,
`description` and `weight`, which orders the sidebar.  `common/` holds two
pages that the GitOps and Clusters topics also include inline; they are hidden
from the sidebar (`toc_hide`) and kept only so their old URLs still answer.

The tutorial tests run the commands each tutorial shows and write what they
print beside the page:

- `tutorial/*_test.go` run the testscripts in `tutorial/_<tutorial>/examples/`.
- Each script writes its files to `tutorial/_<tutorial>/script-<name>/`, and
  the page reads them with the `readfile` shortcode.

`api/core.md` and `api/author.md` are written by `hack/gendoc` from the Go
packages in `api/core/<version>` and `api/author/<version>`.  Do not edit them.

## Mounting

A site mounts each version directory into its content.  Mounted at
`content/docs/<version>`, the pages keep their URLs with no further
configuration.  Mounted elsewhere, such as `content/docs/cli/<version>`, the
site must map the URLs back, by permalinks or `url` front matter it sets in a
cascade.  Exclude the Go tests and the testscript sources:

```yaml
module:
  imports:
    - path: github.com/holos-run/holos
      ignoreConfig: true
      mounts:
        - source: doc/hugo/v1alpha6
          target: content/docs/v1alpha6
          files: ["! **/*_test.go", "! **/examples/**"]
        - source: doc/hugo/v1alpha5
          target: content/docs/v1alpha5
          files: ["! **/*_test.go", "! **/examples/**"]
```

holos-run/holos has no Hugo config, hence `ignoreConfig`.  The generated files
under `_<tutorial>/script-*/` are page resources; Hugo copies them into the
output beside the page unless the site turns that off with
`build: {publishResources: false}` in a cascade.

The pages need:

- `markup.goldmark.renderer.unsafe: true`, since the API reference anchors
  each type with `<a name="BuildPlan"></a>` and links such as `#BuildPlan`
  point at them.
- Heading attributes (`markup.goldmark.parser.attribute.title`, on by
  default), for headings such as `## Configure DNS {#configure-dns}`.
- Docsy's Mermaid support, for the `mermaid` code fences.

## Shortcodes

The pages reference these shortcodes and define none.

| Shortcode | Provided by | Use |
|-----------|-------------|-----|
| `tabpane`, `tab` | Docsy | Tabs.  Every pane is `{{< tabpane text=true persist="disabled" >}}` and every tab `{{% tab header="..." %}}`, so a tab holds markdown.  Docsy persists the chosen tab site-wide by its header text, which would switch every Command and Output pane at once, so every pane disables persistence. |
| `alert` | Docsy | `{{% alert title="Note" color="info" %}}`.  Note is `info`, Tip `success`, Important `primary`, Warning `warning`. |
| `readfile` | the site, see below | A file the tutorial tests generate, shown as code. |
| `youtube` | Hugo | An embedded video. |
| `relref` | Hugo | Links between pages, by a path relative to the page, such as `{{< relref "../api/core.md#BuildPlan" >}}`, so a link resolves wherever the tree is mounted and a broken one fails the build. |

### readfile

```
{{< readfile file="_hello-holos/script-02-hello-holos/tree.txt" code="true" lang="text" highlight="linenos=inline" >}}
```

- `file`: the path relative to the directory of the page's file.  A path
  starting with `/` is relative to the site's content.
- `code`: `"true"` shows the file as a highlighted code block in `lang`.
  Without it, the file is rendered as markdown.
- `lang`: the Chroma language, such as `bash`, `cue`, `yaml`, `diff` or `text`.
- `highlight`: optional Hugo highlight options, such as `linenos=inline`.
  Pages use it where the text refers to line numbers.
- A file that does not exist fails the build.

Docsy's `readfile` takes the same `file`, `code` and `lang` and resolves the
path the same way, so the pages build with it, but it ignores `highlight` and
unescapes HTML entities in the file.  The site overrides it with
`layouts/_shortcodes/readfile.html`:

```go-html-template
{{- $file := .Get "file" | default (.Get 0) -}}
{{- $path := $file -}}
{{- if not (strings.HasPrefix $file "/") -}}
  {{- $path = path.Join "/" .Page.File.Dir $file -}}
{{- end -}}
{{- if not (fileExists $path) -}}
  {{- errorf "Shortcode %q: file %q not found at %s" .Name $path .Position -}}
{{- end -}}
{{- $content := readFile $path -}}
{{- if eq (.Get "code") "true" -}}
  {{- highlight $content (.Get "lang") (.Get "highlight" | default "") -}}
{{- else -}}
  {{- $content | .Page.RenderString -}}
{{- end -}}
```

`.Page.File.Dir` is the page's directory in the mounted content, such as
`docs/v1alpha6/tutorial/`, and `fileExists` and `readFile` read through the
module mounts, so the generated files resolve wherever the tree is mounted.

## Regenerating

```bash
# API reference, for every version (needs gomarkdoc: make go-deps)
go generate ./api/...

# Run the tutorials
go test ./doc/hugo/...

# Run the tutorials and rewrite their output files
make update-docs
```

[Docsy]: https://www.docsy.dev/
