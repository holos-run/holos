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
- Follow the [tutorial]({{< relref "./tutorial/_index.md" >}}) to learn
  Holos by hand, one command at a time.
- Read the [topics]({{< relref "./topics/_index.md" >}}) for the ideas
  behind Holos.
- Read the [code map]({{< relref "./codemap/_index.html" >}}) for how the
  v1beta1 render works inside `holos`.
