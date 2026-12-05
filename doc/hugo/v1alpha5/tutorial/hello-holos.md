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
- **Line 5** The `vendor` directory contains a cached copy of the Helm chart that
was fetched for the component.
- **Line 6**  Rendered manifests are placed within the `deploy` directory following
the structure of the `components/` directory.
- **Line 9** The platform directory is the **main entrypoint** for the `holos
render platform` command.
- **Line 10** `platform.gen.cue` is initialized by `holos init platform` and
contains the Platform spec.
- **Line 11** `podinfo.cue` integrates podinfo with the platform by adding the
component to the platform spec.  We'll add ths file after the next section.
- **Line 13** `resources.cue` Defines the Kubernetes resources available to
manage in CUE.
- **Line 14** `schema.cue` Defines the configuration common to all component
kinds.
- **Line 15** `tags.cue` Defines where component parameter values are injected
into the overall platform configuration.  We don't need to be concerned with
this file until we cover component parameters.
- **Lines 9-15** Initialized by `holos init platform`, user editable after
initialization.

{{% /tab %}}
{{< /tabpane >}}

### Create the Component

Configure the `podinfo` component:

{{< readfile file="_hello-holos/script-02-hello-holos/mkdir-components.sh" code="true" lang="bash" >}}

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

Holos executes `helm template` with locally cached charts to generate:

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

1. A unique name for the component.
2. The component path to the directory containing the CUE files that export a
`BuildPlan` defining the component.

Component parameters are optional and allow re-use of the same component.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Rendering Overview" %}}

Take a look at the other tabs for more detailed sequence diagrams.

```mermaid
---
title: Rendering Overview
---
graph LR
    Platform[<a href="https://holos.run/docs/v1alpha5/api/author/#Platform">Platform</a>]
    Component[<a href="https://holos.run/docs/v1alpha5/api/author/#ComponentConfig">Components</a>]

    Helm[<a href="https://holos.run/docs/v1alpha5/api/author/#Helm">Helm</a>]
    Kustomize[<a href="https://holos.run/docs/v1alpha5/api/author/#Kustomize">Kustomize</a>]
    Kubernetes[<a href="https://holos.run/docs/v1alpha5/api/author/#Kubernetes">Kubernetes</a>]

    BuildPlan[<a href="https://holos.run/docs/v1alpha5/api/core/#BuildPlan">BuildPlan</a>]

    ResourcesArtifact[<a href="https://holos.run/docs/v1alpha5/api/core/#Artifact">Resources<br/>Artifact</a>]
    GitOpsArtifact[<a href="https://holos.run/docs/v1alpha5/api/core/#Artifact">GitOps<br/>Artifact</a>]

    Generators[<a href="https://holos.run/docs/v1alpha5/api/core/#Generator">Generators</a>]
    Transformers[<a href="https://holos.run/docs/v1alpha5/api/core/#Transformer">Transformers</a>]
    Validators[<a href="https://holos.run/docs/v1alpha5/api/core/#Validator">Validators</a>]
    Files[Manifest<br/>Files]

    Platform --> Component
    Component --> Helm --> BuildPlan
    Component --> Kubernetes --> BuildPlan
    Component --> Kustomize --> BuildPlan

    BuildPlan --> ResourcesArtifact --> Generators
    BuildPlan --> GitOpsArtifact --> Generators

    Generators --> Transformers --> Validators --> Files
```

{{% /tab %}}
{{% tab header="Platform Sequence" %}}

```mermaid
---
title: holos render platform sequence diagram
---
sequenceDiagram
  participant HRP as holos<br />render platform
  participant HRC as holos<br />render component
  participant CUE as CUE<br />(embedded)
  participant A as Artifacts
  participant M as Manifests
  HRP ->>+ CUE: Get apiVersion
  HRP ->>+ CUE: Get Platform Definition
  loop For each Component in Platform concurrently
    HRP ->>+ HRC: Execute
    HRC ->>+ CUE: Get apiVersion
    HRC ->>+ CUE: Get BuildPlan
    HRC ->>+ A: Build Artifacts
    A ->>+ HRC: Manifests
    HRC ->>+ M: Write Manifest Files
  end
  Note over M: Ready for deployment
```

{{% /tab %}}
{{% tab header="Component Sequence" %}}

```mermaid
---
title: holos render component sequence diagram
---
sequenceDiagram
  participant HRC as holos<br />render component
  participant CUE as CUE<br />(embedded)
  participant G as Generator<br />(e.g. Helm)
  participant T as Transformer<br />(e.g. Kustomize)
  participant V as Validator<br />(e.g. CUE)
  participant M as Manifests

  HRC ->>+ CUE: Get apiVersion
  HRC ->>+ CUE: Get BuildPlan
  loop For each Artifact in BuildPlan concurrently
    loop For each Generator in Artifact concurrently
        HRC ->>+ G: Generate Config
        G ->>+ HRC: Config
    end
    loop For each Transformer in Artifact sequentially
        HRC ->>+ T: Transform Config
        T ->>+ HRC: Config
    end
    loop For each Validator in Artifact concurrently
        HRC ->>+ V: Validate Config
        V ->>+ HRC: Valid / Invalid
    end
    HRC ->>+ M: Write Artifact File
  end
  Note over M: Ready for deployment
```

{{% /tab %}}
{{< /tabpane >}}

## Next Steps

We've shown how to integrate one Helm chart into the Platform, but we haven't
yet covered multiple Helm charts. Continue with the next tutorial to learn how
Holos makes it easy to inject values into multiple components safely and
efficiently.

[podinfo]: https://github.com/stefanprodan/podinfo
[CUE Module]: https://cuelang.org/docs/reference/modules/
[CUE Tags]: https://cuelang.org/docs/howto/inject-value-into-evaluation-using-tag-attribute/
[Platform]: {{< relref "../api/author.md#Platform" >}}
