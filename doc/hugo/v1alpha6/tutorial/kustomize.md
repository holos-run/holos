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

We'll also explore how Holos manages [kustomize] bases, similar to the Helm kind
covered in the [Helm Values] tutorial.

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
Skip this step if you completed the [Helm Values] tutorial.

Otherwise click the **Generate** tab to generate a blank platform now.
{{% /alert %}}

{{% /tab %}}
{{% tab header="Generate" %}}

Use `holos` to generate a minimal platform directory structure. First, create
and navigate into a blank directory. Then, run the `holos init platform`
command.

{{< readfile file="_kustomize/script-02-kustomize/mkdir-and-init.sh" code="true" lang="bash" >}}

Make a commit to track changes.

{{< readfile file="_kustomize/script-02-kustomize/git-init.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{< /tabpane >}}

### Managing the Component

Create the `httpbin` component directory, and add the `httpbin.cue` and
`httpbin.yaml` files to it for configuration and setup.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Setup" %}}

{{< readfile file="_kustomize/script-02-kustomize/mkdir-component.sh" code="true" lang="bash" >}}

{{% /tab %}}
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

Holos knows the `httpbin.yaml` file is part of the BuildPlan because of the
`KustomizeConfig: Files: "httpbin.yaml": _` line in the `httpbin.cue`.

### Register the Components

Register `httpbin` with the platform by adding the following file to the
platform directory.

{{< readfile file="_kustomize/script-02-kustomize/register-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/register-component-body.cue" code="true" lang="cue" >}}

{{< readfile file="_kustomize/script-02-kustomize/eof-trailer.sh" code="true" lang="bash" >}}

Render the platform.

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

### Inspecting the Build Plan

We can see the [BuildPlan] exported to `holos` by the `holos:
Kustomize.BuildPlan` line in `httpbin.cue`. Holos processes this build plan to
produce the fully rendered manifests.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_kustomize/script-02-kustomize/cue-export.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_kustomize/script-02-kustomize/buildplan-output.cue" code="true" lang="yaml" >}}

{{% /tab %}}
{{< /tabpane >}}

### Transforming Manifests

Review the BuildPlan exported in the previous command:

1. The [File Generator] copies the plain `httpbin.yaml` file into the build.
2. The [Kustomize Transformer] uses `httpbin.yaml` as an input resource.
3. The final artifact is the output from Kustomize.

This BuildPlan transforms the raw YAML by labeling all of the resources with
`"app.kubernetes.io/name": "httpbin"` using the [KustomizeConfig] `CommonLabels`
field.

To complete the integration with Prometheus, annotate the Service with
`prometheus.io/probe: "true"`. Holos makes this easier with CUE, so there's no
need to edit any YAML files manually.

Add a new `patches.cue` file to the `httpbin` component with the following
content.

{{< readfile file="_kustomize/script-02-kustomize/httpbin-patch-header.sh" code="true" lang="bash" >}}

{{< readfile file="_kustomize/script-02-kustomize/httpbin-patch-body.cue" code="true" lang="bash" highlight="linenos=inline" >}}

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
annotation.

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

## Trying Locally

Optionally, apply the manifests rendered by Holos to a [Local Cluster] for
testing and validation.

## Next Steps

In this tutorial, we learned how Holos simplifies managing [httpbin], which is
distributed as a Kustomize base. We used a Kustomize component similar to the
Helm component covered previously. Holos provides a straightforward way to
customize any component, demonstrated by patching an annotation onto the
`httpbin` Service.

Continue with the tutorial to learn how Holos facilitates certificate management
and makes services accessible outside of a cluster.

[httpbin]: https://github.com/mccutchen/go-httpbin/tree/v2.15.0
[prometheus]: https://github.com/prometheus-community/helm-charts/tree/prometheus-25.27.0/charts/prometheus
[blackbox]: https://github.com/prometheus-community/helm-charts/tree/prometheus-blackbox-exporter-9.0.1/charts/prometheus-blackbox-exporter
[kustomize]: https://kubectl.docs.kubernetes.io/references/kustomize/kustomization/

[Helm Values]: {{< relref "./helm-values.md" >}}
[File Generator]: {{< relref "../api/core.md#File" >}}
[Kustomize Transformer]: {{< relref "../api/core.md#Kustomize" >}}
[BuildPlan]: {{< relref "../api/core.md#BuildPlan" >}}
[KustomizeConfig]: {{< relref "../api/author.md#KustomizeConfig" >}}
[Local Cluster]: {{< relref "../topics/local-cluster.md" >}}
