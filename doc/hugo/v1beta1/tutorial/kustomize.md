---
title: Kustomize
description: Holos makes it easy to Kustomize configuration.
weight: 45
---
## Overview

In the previous tutorial, we learned how Holos simplifies the holistic
integration of the [prometheus] and [blackbox] charts, ensuring they are
configured in sync.

In this tutorial, we'll go a step further by integrating the [httpbin] service
with Prometheus and Blackbox to automatically probe for availability.

We'll also explore how Holos manages [kustomize] bases, similar to the Helm
component covered in the [Helm Values] tutorial.

## The Code

### Holos Version

Ensure you have a current version of `holos` installed.  This document was
tested with the following version.

{{< readfile file="_kustomize/script-01-holos-version/command.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-01-holos-version/output.txt" code="true" lang="text" >}}

### Generating the structure

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Optional" %}}

{{% alert title="Note" color="info" %}}
Skip this step if you completed the [Helm Values] tutorial, and type the
commands below in the platform directory you made there.

Otherwise click the **Generate** tab to generate a blank platform now.
{{% /alert %}}

{{% /tab %}}
{{% tab header="Generate" %}}

Use `holos` to generate a minimal platform directory structure. First, create
and navigate into a blank directory. Then, run the `holos init platform`
command.

{{< readfile file="_kustomize/script-02-kustomize/mkdir-and-init.sh" code="true" lang="bash" >}}

Make an initial commit to track changes.  Git needs to know who you are to
commit, so if you have not set your name and email yet, run `git config --global
user.name` and `git config --global user.email` first.  The commands use
`git init -b main` so the branch is named `main` whatever your git default is.
The commit hashes in the output on this page will differ from yours.  If your
git signs commits and prompts for a key, add `-c commit.gpgsign=false` after
`git` in the commit commands, or sign them as usual.

{{< readfile file="_kustomize/script-02-kustomize/git-init.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{< /tabpane >}}

### Managing the Component

Create the `httpbin` component directory.

{{< readfile file="_kustomize/script-02-kustomize/mkdir-component.sh" code="true" lang="bash" >}}

Each v1beta1 component needs two small files that say which API version it
uses, `typemeta.yaml` and `typemeta.cue`.  The [Hello Holos]({{< relref "hello-holos.md" >}}) tutorial explains them.  Write them for the `httpbin`
component:

{{< readfile file="_kustomize/script-02-kustomize/typemeta-yaml-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/typemeta-yaml-body.yaml" code="true" lang="yaml" >}}

{{< readfile file="_kustomize/script-02-kustomize/eof-trailer.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/typemeta-cue-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/typemeta-cue-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_kustomize/script-02-kustomize/eof-trailer.sh" code="true" lang="bash" >}}

Then add the `httpbin.cue` and `httpbin.yaml` files to the component for
configuration and setup.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="httpbin.cue" %}}

{{< readfile file="_kustomize/script-02-kustomize/httpbin-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/httpbin-component-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_kustomize/script-02-kustomize/eof-trailer.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="httpbin.yaml" %}}

{{< readfile file="_kustomize/script-02-kustomize/httpbin-yaml-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/httpbin-yaml-body.yaml" code="true" lang="yaml" highlight="linenos=inline" >}}

{{< readfile file="_kustomize/script-02-kustomize/eof-trailer.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{< /tabpane >}}

The `holos: Kustomize.TaskSet` line exports a [TaskSet]({{< relref "../api/core.md#type-taskset" >}}) for the component.
Holos knows the `httpbin.yaml` file is part of the TaskSet because of the
`KustomizeConfig: Files: "httpbin.yaml": _` line in the `httpbin.cue`.

### Register the Components

Register `httpbin` with the platform by adding the following file to the
platform directory.  The key `httpbin` under `platform: components` is the key
of the component.

{{< readfile file="_kustomize/script-02-kustomize/register-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/register-component-body.cue" code="true" lang="cue" >}}

{{< readfile file="_kustomize/script-02-kustomize/eof-trailer.sh" code="true" lang="bash" >}}

Render the platform.  Holos prints how long each step took at the end of its
lines, and the output on this page leaves the times out.  The render also writes
`deploy/holos.manifest.json` and its checksum, which list the rendered
components.  See the [upgrade guide]({{< relref "../upgrade.md" >}})
for the manifest.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_kustomize/script-02-kustomize/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_kustomize/script-02-kustomize/register-component-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Commit the results.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_kustomize/script-02-kustomize/git-commit-component.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_kustomize/script-02-kustomize/git-commit-component-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

### Inspecting the TaskSet

We can see the TaskSet that Holos builds from the `holos: Kustomize.TaskSet`
line in `httpbin.cue` with `holos show buildplans`.  Holos runs the tasks of
this TaskSet to produce the fully rendered manifests.  The `sed` leaves out the
`buildContext`, which holds paths on your machine.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_kustomize/script-02-kustomize/show-buildplans.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_kustomize/script-02-kustomize/taskset-output.yaml" code="true" lang="yaml" >}}

{{% /tab %}}
{{< /tabpane >}}

### Transforming Manifests

Review the TaskSet printed in the previous command.  The output lists the tasks
by name, which is not the order they run in.  The inputs and outputs of the
tasks decide that order.

1. The `resources` task makes `resources.gen.yaml` from the component's
   Resources, which this component leaves empty.
2. The `file-httpbin-yaml` task copies the plain `httpbin.yaml` file into the
   build.
3. The `kustomize` task runs after those two, because it lists their outputs,
   `resources.gen.yaml` and `httpbin.yaml`, as its `inputs`.  Kustomize uses
   them as input resources and writes `httpbin.gen.yaml`.
4. The `deploy` task runs last.  It takes `httpbin.gen.yaml` from Kustomize and
   writes it as the rendered manifest.

This TaskSet transforms the raw YAML by labeling all of the resources with
`"app.kubernetes.io/name": "httpbin"` using the [KustomizeConfig]({{< relref "../api/author.md#type-kustomizeconfig" >}}) `CommonLabels`
field.

To complete the integration with Prometheus, annotate the Service with
`prometheus.io/probe: "true"`. Holos makes this easier with CUE, so there's no
need to edit any YAML files manually.

Add a new `patches.cue` file to the `httpbin` component with the following
content.

{{< readfile file="_kustomize/script-02-kustomize/httpbin-patch-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/httpbin-patch-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_kustomize/script-02-kustomize/eof-trailer.sh" code="true" lang="bash" >}}

{{% alert title="Note" color="info" %}}
We use a hidden `_patches` field to easily unify data into a struct, then
convert the struct into a list for export.
{{% /alert %}}

## Reviewing Changes

Render the platform to see the result of the kustomization patch.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_kustomize/script-02-kustomize/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_kustomize/script-02-kustomize/kustomize-patch-render-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Holos is configuring Kustomize to patch the plain `httpbin.yaml` file with the
annotation.  The diff shows only the rendered component, not the changed
`deploy/holos.manifest.json`.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_kustomize/script-02-kustomize/git-diff.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_kustomize/script-02-kustomize/git.diff" code="true" lang="diff" >}}

{{% /tab %}}
{{< /tabpane >}}

Add and commit the final changes.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_kustomize/script-02-kustomize/git-commit-final.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_kustomize/script-02-kustomize/git-commit-final-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

## Next Steps

In this tutorial, we learned how Holos simplifies managing [httpbin], which is
distributed as a Kustomize base. We used a `#Kustomize` component similar to the
`#Helm` component covered previously. Holos provides a straightforward way to
customize any component, demonstrated by patching an annotation onto the
`httpbin` Service.

The [CUE]({{< relref "cue.md" >}}) tutorial comes next, and then
[Validators]({{< relref "validators.md" >}}).

[httpbin]: https://github.com/mccutchen/go-httpbin/tree/v2.15.0
[prometheus]: https://github.com/prometheus-community/helm-charts/tree/prometheus-25.27.0/charts/prometheus
[blackbox]: https://github.com/prometheus-community/helm-charts/tree/prometheus-blackbox-exporter-9.0.1/charts/prometheus-blackbox-exporter
[kustomize]: https://kubectl.docs.kubernetes.io/references/kustomize/kustomization/

[Helm Values]: {{< relref "./helm-values.md" >}}
