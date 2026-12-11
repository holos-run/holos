---
title: Hello Holos
description: Configure a simple Hello World service with Holos.
weight: 30
---
## Overview

Like a traditional "Hello World" program, we'll start by configuring the
[podinfo Helm chart][podinfo] to output a greeting from a Kubernetes Service.
This introduces the core concept of wrapping Helm charts as Holos Components.

## Implementation

### Holos Version

Ensure you have a current version of `holos` installed.  This document was
tested with the following version.

{{< readfile file="_hello-holos/script-01-holos-version/command.sh" code="true" lang="bash" >}}

{{< readfile file="_hello-holos/script-01-holos-version/output.txt" code="true" lang="text" >}}

### Initialize Platform Structure

Create and initialize a minimal platform:

{{< readfile file="_hello-holos/script-02-hello-holos/mkdir-and-init.sh" code="true" lang="bash" >}}

For reference, the directory structure you will attain by the end of this tutorial
is listed below (NOTE: we have omitted the `cue.mod` directory for brevity):

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Tree" %}}

{{< readfile file="_hello-holos/script-02-hello-holos/tree.txt" code="true" lang="text" highlight="linenos=inline" >}}

{{% /tab %}}
{{% tab header="Details" %}}

{{< readfile file="_hello-holos/script-02-hello-holos/tree.txt" code="true" lang="text" highlight="linenos=inline" >}}

- **Line 1** The platform root is the `holos-tutorial` directory we created.
- **Line 2** This tutorial places components in `components/`.  They may reside
anywhere.
- **Line 3** A component is a collection of `*.cue` files at a path.
- **Line 4** We'll create this file and configure the podinfo helm chart in the
next section.
- **Lines 5-6** `typemeta.cue` and `typemeta.yaml` tell holos which API version
the component uses.  We'll create them in the next section too.
- **Line 7** The `vendor` directory contains a cached copy of the Helm chart that
was fetched for the component.
- **Line 8** Rendered manifests are placed within the `deploy` directory following
the structure of the `components/` directory.
- **Lines 11-12** `holos.manifest.json` and its checksum record each file the
render wrote.  See [Manifests](#manifests) below.
- **Line 13** The platform directory is the **main entrypoint** for the `holos
render platform` command.
- **Line 14** `platform.gen.cue` is initialized by `holos init platform` and
declares the `platform` struct, which holds the components.
- **Line 15** `podinfo.cue` integrates podinfo with the platform by adding the
component to the `platform` struct.  We'll add this file after the next section.
- **Lines 16-17** `typemeta.cue` and `typemeta.yaml` tell holos that the
platform uses the `v1beta1` API.
- **Line 18** `resources.cue` Defines the Kubernetes resources available to
manage in CUE.
- **Line 19** `schema.cue` Defines the configuration common to all component
kinds.
- **Line 20** `tags.cue` Defines where component parameter values are injected
into the overall platform configuration.  We don't need to be concerned with
this file until we cover component parameters.
- **Lines 13-14 and 16-20** Initialized by `holos init platform`, user editable after
initialization.

{{% /tab %}}
{{< /tabpane >}}

### Create the Component

Configure the `podinfo` component.  First make its directory:

{{< readfile file="_hello-holos/script-02-hello-holos/mkdir-components.sh" code="true" lang="bash" >}}

A v1beta1 component needs two small files that say which API version it uses.
`typemeta.yaml` names the version and the kind of resource the component
produces, a `TaskSet`:

{{< readfile file="_hello-holos/script-02-hello-holos/typemeta-yaml-header.sh" code="true" lang="bash" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/typemeta-yaml-body.yaml" code="true" lang="yaml" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/eof-trailer.sh" code="true" lang="bash" >}}

`typemeta.cue` embeds that file into the `holos` field, which is the field
`holos render platform` reads from the component.  Without these files holos
cannot tell which API version the component uses.

{{< readfile file="_hello-holos/script-02-hello-holos/typemeta-cue-header.sh" code="true" lang="bash" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/typemeta-cue-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/eof-trailer.sh" code="true" lang="bash" >}}

Now configure the podinfo Helm chart:

{{< readfile file="_hello-holos/script-02-hello-holos/podinfo-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/podinfo-component-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/eof-trailer.sh" code="true" lang="bash" >}}

{{% alert title="Important" color="primary" %}}
Like Go packages, CUE loads all `*.cue` files in the component directory to
define the component.
{{% /alert %}}

{{% alert title="Note" color="info" %}}
CUE recursively loads `*.cue` files from the component directory up to the
platform root. For example, `#Helm` referenced on line 6 is defined in
root-level `schema.cue`.
{{% /alert %}}

### Add to Platform

Register the `podinfo` component in `platform/podinfo.cue`:

{{< readfile file="_hello-holos/script-02-hello-holos/register-podinfo-header.sh" code="true" lang="bash" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/register-podinfo-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/eof-trailer.sh" code="true" lang="bash" >}}

{{% alert title="Tip" color="success" %}}
Parameter names are unrestricted, except for the reserved `holos_` prefix.
{{% /alert %}}

## Generate Manifests

Render the `podinfo` configuration:

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_hello-holos/script-02-hello-holos/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_hello-holos/script-02-hello-holos/register-components-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Holos also prints how long each step took, at the end of its lines.  The output
above leaves the times out.  Holos executes `helm template` with locally cached
charts to generate:

{{< readfile file="_hello-holos/script-02-hello-holos/podinfo-rendered-path.sh" code="true" lang="text" >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Service" %}}

{{< readfile file="_hello-holos/script-02-hello-holos/rendered-service.yaml" code="true" lang="yaml" highlight="linenos=inline" >}}

{{% /tab %}}
{{% tab header="Deployment" %}}

{{< readfile file="_hello-holos/script-02-hello-holos/rendered-deployment.yaml" code="true" lang="yaml" highlight="linenos=inline" >}}

{{% /tab %}}
{{< /tabpane >}}

Holos renders the component with the greeting injected from the platform spec.

{{< readfile file="_hello-holos/script-02-hello-holos/grep-for-message.sh" code="true" lang="bash" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/grepped-output.txt" code="true" lang="yaml" >}}

### Manifests

The render also wrote `deploy/holos.manifest.json` and its checksum,
`deploy/holos.manifest.json.sha256`.  The manifest lists each file the render
wrote, so the next render can delete a file that the CUE no longer produces.  Its
start looks like this:

{{< readfile file="_hello-holos/script-02-hello-holos/manifest-head.sh" code="true" lang="bash" >}}

{{< readfile file="_hello-holos/script-02-hello-holos/manifest-head-output.txt" code="true" lang="json" >}}

See the [upgrade guide]({{< relref "../upgrade.md" >}}) for how the
manifest and pruning work.

## Breaking it down

We run `holos render platform` because the CUE files in the platform directory
export a [Platform] resource to `holos`.

{{% alert title="Important" color="primary" %}}
The `platform/` directory is the default entry point to the platform rendering
process.  Override with `--platform <dir>`.
{{% /alert %}}

Components are the building blocks of a Platform. The `platform/podinfo.cue`
file integrates the `podinfo` component with the Platform.

Holos requires two fields to integrate a component with the platform:

1. A unique name for the component.  Here the key `podinfo` in
   `platform: components` is the component key, and `name` is the component name.
2. The component path to the directory containing the CUE files that export a
[TaskSet] defining the component.

A TaskSet holds the tasks that produce the component's manifests, such as
fetching and templating a Helm chart.  Holos runs them in order of what each
task reads and writes, and writes the result to `deploy/`.

Component parameters are optional and allow re-use of the same component.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Rendering Overview" %}}

Take a look at the other tabs for more detailed sequence diagrams.

```mermaid
---
title: Rendering Overview
---
graph LR
    Platform[Platform]
    Component[Components]

    Helm[Helm]
    Kustomize[Kustomize]
    Kubernetes[Kubernetes]

    TaskSet[TaskSet]
    Tasks[Tasks]
    Files[Manifest<br/>Files]

    Platform --> Component
    Component --> Helm --> TaskSet
    Component --> Kubernetes --> TaskSet
    Component --> Kustomize --> TaskSet

    TaskSet --> Tasks --> Files
```

{{% /tab %}}
{{% tab header="Platform Sequence" %}}

```mermaid
---
title: holos render platform sequence diagram
---
sequenceDiagram
  participant HRP as holos<br />render platform
  participant CUE as CUE<br />(embedded)
  participant T as Tasks
  participant M as Manifests
  HRP ->>+ CUE: Get apiVersion
  HRP ->>+ CUE: Get Platform Definition
  loop For each Component in Platform
    HRP ->>+ CUE: Get TaskSet
  end
  HRP ->>+ T: Run the tasks of every TaskSet as one graph
  T ->>+ HRP: Manifests
  HRP ->>+ M: Write Manifest Files and holos.manifest.json
  Note over M: Ready for deployment
```

{{% /tab %}}
{{% tab header="Component Sequence" %}}

```mermaid
---
title: component task sequence diagram
---
sequenceDiagram
  participant HRP as holos<br />render platform
  participant H as Helm task<br />(helm template)
  participant K as Kustomize task
  participant M as Manifests

  HRP ->>+ H: Pull and template the chart
  H ->>+ HRP: Config
  HRP ->>+ K: Transform the config
  K ->>+ HRP: Config
  HRP ->>+ M: Write the artifact file
  Note over M: Ready for deployment
```

{{% /tab %}}
{{< /tabpane >}}

## Next Steps

We've shown how to integrate one Helm chart into the Platform.  Next, learn how
Holos injects values into multiple Helm charts safely and efficiently in the
[Helm Values]({{< relref "helm-values.md" >}}) tutorial.

[podinfo]: https://github.com/stefanprodan/podinfo
[Platform]: {{< relref "../api/author.md#type-platform" >}}
[TaskSet]: {{< relref "../api/core.md#type-taskset" >}}
