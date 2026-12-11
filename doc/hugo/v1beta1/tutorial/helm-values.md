---
title: Helm Values
description: Holos provides values to multiple charts easily and safely.
weight: 40
---
## Overview

Holos simplifies integrating multiple Helm charts by adding valuable
capabilities to Helm and Kustomize:

1. Inject the same value into multiple charts more safely than using Helm alone.
2. Add strong type checking and validation for Helm input values.
3. Implement the [rendered manifests pattern].

In this tutorial, we'll manage the [prometheus] and [blackbox] Helm charts. By
default, the upstream `values.yaml` files are misconfigured, causing Prometheus
to connect to Blackbox at the wrong host and port.

## The Video

The video below enhances this tutorial by offering greater detail on the issue
of poorly integrated Helm charts and the solution we've provided. If you're
looking for a deeper explanation of the code being presented, this video is a great
resource.

This video was recorded with an earlier API version of Holos. The commands and
files below are for the v1beta1 API, so they differ from what the video shows
in a few places, such as the `typemeta` files and `TaskSet`.

<!-- cspell:disable-next-line -->
{{< youtube PSdceGlhHGo >}}

## The Code

### Holos Version

Ensure you have a current version of `holos` installed.  This document was
tested with the following version.

{{< readfile file="_helm-values/script-01-holos-version/command.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-01-holos-version/output.txt" code="true" lang="text" >}}

### Generating the structure

Use `holos` to generate a minimal platform directory structure. First, create
and navigate into a blank directory, then use the `holos init platform` command:

{{< readfile file="_helm-values/script-02-helm-values/mkdir-and-init.sh" code="true" lang="bash" >}}

Make an initial commit to track changes.  Git needs to know who you are to
commit, so if you have not set your name and email yet, run `git config --global
user.name` and `git config --global user.email` first.  The commands use
`git init -b main` so the branch is named `main` whatever your git default is.
The commit hashes in the output on this page will differ from yours.  If your
git signs commits and prompts for a key, add `-c commit.gpgsign=false` after
`git` in the commit commands, or sign them as usual.

{{< readfile file="_helm-values/script-02-helm-values/git-init.sh" code="true" lang="bash" >}}

### Managing the Components

Create the `prometheus` and `blackbox` component directories.

{{< readfile file="_helm-values/script-02-helm-values/mkdir-components.sh" code="true" lang="bash" >}}

Each v1beta1 component needs two small files that say which API version it
uses, `typemeta.yaml` and `typemeta.cue`.  The [Hello Holos]({{< relref "hello-holos.md" >}}) tutorial explains them.  Write them for the `prometheus`
component:

{{< readfile file="_helm-values/script-02-helm-values/typemeta-yaml-header.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/typemeta-yaml-body.yaml" code="true" lang="yaml" >}}

{{< readfile file="_helm-values/script-02-helm-values/eof-trailer.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/typemeta-cue-header.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/typemeta-cue-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_helm-values/script-02-helm-values/eof-trailer.sh" code="true" lang="bash" >}}

The files are the same for every component, so copy them to the `blackbox`
component instead of typing them again:

{{< readfile file="_helm-values/script-02-helm-values/copy-typemeta.sh" code="true" lang="bash" >}}

Then add each of the following files.  Each `holos` field is a `TaskSet` that
renders one Helm chart.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="prometheus.cue" %}}

{{< readfile file="_helm-values/script-02-helm-values/prometheus-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/prometheus-component-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_helm-values/script-02-helm-values/eof-trailer.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="blackbox.cue" %}}

{{< readfile file="_helm-values/script-02-helm-values/blackbox-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/blackbox-component-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_helm-values/script-02-helm-values/eof-trailer.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{< /tabpane >}}

### Register the Components

Register the components with the platform by adding the following file to the platform directory.

{{< readfile file="_helm-values/script-02-helm-values/register-components-header.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/register-components-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_helm-values/script-02-helm-values/eof-trailer.sh" code="true" lang="bash" >}}

Render the platform.  Holos renders the two components at the same time, so
the order of the first lines can differ on your machine.  Holos also prints how
long each step took at the end of its lines, and the output on this page leaves
the times out.  The first render
reports 10 tasks because it also runs one task for each chart, which pulls the
chart into the component's `vendor` directory.  Later renders find the charts
there, pull nothing, and report 8 tasks.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/register-components-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Commit the results.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/register-components-git-commit.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/register-components-git-commit-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

### Importing Helm Values

Holos renders Helm charts with their default values. We can import these default
values into CUE to work with them as structured data instead of text markup.

{{< readfile file="_helm-values/script-02-helm-values/import-prometheus-values.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/import-blackbox-values.sh" code="true" lang="bash" >}}

These commands convert the YAML data into CUE code and nest the values under the
`Values` field of the `Helm` struct.

{{% alert title="Important" color="primary" %}}
CUE unifies `values.cue` with the other `*.cue` files in the same directory.
{{% /alert %}}

Render the platform using `holos render platform` and commit the results.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/import-values-render-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/import-values-git-commit.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/import-values-git-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

### Managing Common Configuration

To manage shared configuration for both Helm charts, define a structure that
holds the common configuration values. Create a `config` directory at the root
of the repository, and place the configuration file there to ensure it is
accessible to all components.

{{< readfile file="_helm-values/script-02-helm-values/mkdir-common-config.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/blackbox-common-config-header.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/blackbox-common-config-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_helm-values/script-02-helm-values/eof-trailer.sh" code="true" lang="bash" highlight="linenos=inline" >}}

{{% alert title="Important" color="primary" %}}
1. CUE loads and unifies all `*.cue` files from the root directory containing
`cue.mod` to the leaf component path directory.
2. CUE validates types _and_ constraints.  Validation with CUE is better than
languages with only type checking.
{{% /alert %}}

Add and commit the configuration.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/blackbox-common-config-git-commit.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/blackbox-common-config-git-output.txt" code="true" lang="bash" >}}

{{% /tab %}}
{{< /tabpane >}}

### Using Common Configuration Across Components

Referencing common configuration across multiple components is straightforward
and reliable using Holos and CUE. Configuration can be imported where necessary
following [CUE module standards], which are similar to Golang.

To apply the common configuration, patch the two `values.cue` files, or manually
edit them to import the configuration and reference `prometheus.blackbox.host`
and `prometheus.blackbox.port`.  First write the patch to `values.patch`:

{{< readfile file="_helm-values/script-02-helm-values/values-patch-header.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/values-patch-body.patch" code="true" lang="diff" >}}

{{< readfile file="_helm-values/script-02-helm-values/eof-trailer.sh" code="true" lang="bash" >}}

Then apply it from the platform root:

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/common-config-patch.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/common-config-patch.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{% alert title="Important" color="primary" %}}
Both charts now use the same values in lock step.  Holos and CUE integrate them
safely and easily.
{{% /alert %}}

Remove the patch file, then commit the changes.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/common-config-rm.sh" code="true" lang="bash" >}}

{{< readfile file="_helm-values/script-02-helm-values/common-config-git.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/common-config-git-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

## Reviewing Changes

Holos makes it easy to view and review platform-wide changes. Render the
platform to observe how both Prometheus and Blackbox update in sync.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/reviewing-changes-render-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Changes are easily visible in version control.  The render also changes
`deploy/holos.manifest.json` and its checksum, so the diff below shows only the
rendered components.  See the [upgrade guide]({{< relref "../upgrade.md" >}})
for the manifest.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/git-diff.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/git.diff" code="true" lang="diff" >}}

{{% /tab %}}
{{< /tabpane >}}

From the diff, we can see this change will:

1. Reconfigure the Blackbox Exporter host from `prometheus-blackbox-exporter` to `blackbox`.
2. Have no effect on the Blackbox service port, as it was already using the default `9115`.
3. Reconfigure Prometheus to query the Blackbox Exporter at the correct host and port, `blackbox:9115`.

Without this change, Prometheus incorrectly assumed Blackbox was listening at
`blackbox` on port `80` when it was actually listening at
`prometheus-blackbox-exporter` on port `9115`. Going forward, changing the
Blackbox host or port will reconfigure both charts correctly.

Commit the changes and proceed to deploy them.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_helm-values/script-02-helm-values/reviewing-changes-git-commit.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_helm-values/script-02-helm-values/reviewing-changes-git-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

## Next Steps

In this tutorial, we learned how Holos simplifies the holistic integration of
the [prometheus] and [blackbox] charts, ensuring they are configured
consistently. By using Holos, we overcome the limitations of relying solely on
Helm, which lacks an effective method to configure both charts to use the same
service endpoint.

Continue with the [Kustomize]({{< relref "kustomize.md" >}}) tutorial to learn how
Holos manages a Kustomize base the way it manages a Helm chart.

[rendered manifests pattern]: https://akuity.io/blog/the-rendered-manifests-pattern
[prometheus]: https://github.com/prometheus-community/helm-charts/tree/prometheus-25.27.0/charts/prometheus
[blackbox]: https://github.com/prometheus-community/helm-charts/tree/prometheus-blackbox-exporter-9.0.1/charts/prometheus-blackbox-exporter
[CUE module standards]: https://cuelang.org/docs/concept/modules-packages-instances/

