---
title: Architecture
description: Architecture diagrams.
weight: 100
---
Holos renders a platform in one flow:

```text
Platform -> Components -> TaskSet -> Tasks -> Manifests
```

A component produces a `TaskSet`, a graph of tasks.  A task is one unit of work,
such as pulling a Helm chart, running `kustomize build` or running a command.
Each task names the files it reads and the file it writes, and holos orders the
tasks from those names.  See the [core schema]({{< relref "../api/core.md" >}})
for each field.

## Platform Rendering Sequence

`holos render platform` compiles every component of the platform, merges their
TaskSets into one graph, runs the tasks concurrently where their inputs allow,
and then writes the manifest files.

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
  loop For each component in the platform concurrently
    HRP ->>+ CUE: Get TaskSet
  end
  Note over HRP: Merge the TaskSets into one graph
  HRP ->>+ T: Run each task when its inputs are ready
  T ->>+ HRP: Task outputs
  HRP ->>+ M: Write manifest files and holos.manifest.json
  Note over M: Ready for deployment
```

## Task Execution Sequence

A task depends on the tasks that write the files it reads, so holos runs a Helm
task before the Kustomize task that reads its output, and runs independent
tasks at the same time.  The final tasks write the artifact files.

```mermaid
---
title: TaskSet execution sequence diagram
---
sequenceDiagram
  participant HRP as holos<br />render platform
  participant CUE as CUE<br />(embedded)
  participant H as Helm task
  participant K as Kustomize task
  participant C as Command task<br />(e.g. validate)
  participant M as Manifests

  HRP ->>+ CUE: Get TaskSet
  HRP ->>+ H: Run (no inputs)
  H ->>+ HRP: Output file
  HRP ->>+ K: Run (reads the Helm output)
  K ->>+ HRP: Output file
  HRP ->>+ C: Run (reads the Kustomize output)
  C ->>+ HRP: Pass / Fail
  HRP ->>+ M: Write artifact file
  Note over M: Ready for deployment
```
