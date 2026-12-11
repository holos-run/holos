---
title: Overview
description: Learn how Holos integrates software into a holistic platform.
weight: 10
---
## Overview

Holos is a configuration management tool for Kubernetes implementing the
[rendered manifests pattern]. It handles configurations ranging from single
resources to multi-cluster platforms across regions.

Key components:
- Platform schemas defining component integration
- Building blocks unifying Helm, Kustomize and Kubernetes configs with CUE
- A TaskSet for each component, a graph of tasks that generate, transform and
  validate manifests

Holos renders a platform in one flow: the Platform lists Components, each
Component produces a TaskSet, the TaskSet runs its Tasks, and the Tasks write
the Manifests.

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
    Files[Manifests]

    Platform --> Component
    Component --> Helm --> TaskSet
    Component --> Kubernetes --> TaskSet
    Component --> Kustomize --> TaskSet

    TaskSet --> Tasks --> Files
```

## Video

The video below was recorded with an earlier API version, and the ideas still
hold. It offers a basic overview of Holos by walking you through the
tooling gap at the Kubernetes integration layer and demonstrating how to
integrate multiple Helm charts using data from CUE.

<!-- cspell:disable-next-line -->
{{< youtube PSdceGlhHGo >}}

## Holos' role in your organization

Platform engineers use Holos to generate Kubernetes manifests, both locally and
in CI pipelines. The manifests are committed to version control and deployed via
GitOps tools like ArgoCD or Flux.

Holos integrates seamlessly with existing Helm charts, Kustomize bases, and
other version-controlled configurations.

## Advantages of Holos

### Safe

Holos leverages [CUE] for strong typing and validation of configuration data,
ensuring consistent output from Helm and other tools.

### Consistent

A unified flow of tasks processes all configurations - whether from CUE, Helm,
or Kustomize - through the same well-defined steps.

### Flexible

Composable tasks for generation, transformation, validation and
integration let teams assemble workflows that match their needs.

The core is intentionally unopinionated about platform configuration patterns.
Common needs like environments and clusters are provided as customizable
[topics] recipes rather than enforced structures.

## Getting Help

Get support through our [Discord] channel or [GitHub discussions]. Configuration
challenges arise at all experience levels - we welcome your questions and are
here to help.

[rendered manifests pattern]: https://akuity.io/blog/the-rendered-manifests-pattern
[CUE]: https://cuelang.org/
[Discord]: https://discord.gg/JgDVbNpye7
[GitHub discussions]: https://github.com/holos-run/holos/discussions
[Why CUE for Configuration]: https://holos.run/blog/why-cue-for-configuration/
[topics]: {{< relref "../topics/_index.md" >}}
