---
title: Glossary
weight: 70
---
This page describes the terms used within the context of Holos. The terms of the
distribution built on Holos, such as sites, clusters and variants, are in the
[distro glossary](https://holos.run/docs/distro/glossary/), which this page does not repeat.

## TaskSet

A TaskSet is the resource a v1beta1 component produces. It holds the component's
[Tasks]({{< relref "../api/core.md#type-task" >}}) in `spec.tasks`,
a struct keyed by task name, and replaces the BuildPlan. Holos merges the
TaskSets of all components into one platform-wide graph of tasks.
See [TaskSet]({{< relref "../api/core.md#type-taskset" >}}).

## Task

A Task is the single unit of work in a TaskSet. Its kind says what it does:
`Resources`, `Data`, `Helm`, `File`, `Kustomize`, `Join`, `Command` or
`Artifact`.
A task names the tasks it needs in `dependsOn`, which makes the order explicit.
A Task replaces the Generator, Transformer and Validator of v1alpha6, and a
validator is a `Command` task that takes inputs and writes no output.
See [Task]({{< relref "../api/core.md#type-task" >}}).

## Component key

The component key is the name of a component in `platform: components`, such as
`podinfo`. It is unique within a platform, unlike a component's path or `name`,
because a platform can render the same component more than once. Holos names a
task in the platform's graph by the component key, a colon and the task name,
such as `podinfo:helm`.

## BuildPlan

A term of v1alpha5 and v1alpha6. The BuildPlan was the resource a component
produced, listing its Generators, Transformers and Validators. In v1beta1 the
[TaskSet](#taskset) replaces it.

## Generator

A term of v1alpha5 and v1alpha6. A Generator produced a manifest from a Helm
chart, CUE resources or a file. In v1beta1 a `Helm`, `Resources` or `File`
[Task](#task) does this.

## Transformer

A term of v1alpha5 and v1alpha6. A Transformer changed the output of earlier
steps, with Kustomize or by joining them. In v1beta1 a `Kustomize` or `Join`
[Task](#task) does this.

## Validator

A term of v1alpha5 and v1alpha6. A Validator checked the rendered manifests
against a policy. In v1beta1 a `Command` [Task](#task) with inputs and no output
does this.
