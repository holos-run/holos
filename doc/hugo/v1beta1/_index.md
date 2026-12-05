---
title: Holos CLI v1beta1
linkTitle: v1beta1
description: Documentation of the holos command line tool for the v1beta1 API.
---
v1beta1 renders a platform in one process, as one graph of tasks.  Tasks that
set `dedupe: true` and do the same work share one run.  The render records the files it writes in
`holos.manifest.json` and deletes the files it no longer writes.

- Read the [upgrade guide]({{< relref "./upgrade.md" >}}) to move a v1alpha5
  or v1alpha6 platform to v1beta1.
- Read the [schema reference]({{< relref "./api/_index.md" >}}) for the
  `TaskSet`, `Task` and `Platform` types.
