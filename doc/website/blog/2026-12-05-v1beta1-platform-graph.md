---
slug: v1beta1-platform-graph
title: One task graph for the whole platform
authors: [jeff]
tags: [holos, tech, helm]
description: A v1beta1 platform renders in one process, as one graph of tasks. Tasks that ask to share a run do the work once, and a manifest lets holos remove stale files.
draft: true
---

Holos v0.107.0 and v0.108.0 add the v1beta1 platform. A v1beta1 platform
renders in one process, as one graph of tasks. A task can share its run with
every task that does the same work. The render writes a manifest of the files
it manages, and it deletes the files it no longer writes.

You can upgrade the platform first and keep every component as it is. The
components can then move to v1beta1 one at a time.

<!-- truncate -->

## The problem

Before v1beta1, `holos render platform` rendered each component in its own
subprocess. No component knew what the others did, so components often did
the same work again. The usual case is a Helm chart that two or more
components render with the same values. Our
[distro](https://github.com/holos-run/distro) platform renders cert-manager,
trust-manager and external-secrets with the same output on all 5 of its
clusters.

Holos also had three faults, and each repository that used it worked around
them:

- A platform whose CUE is bottom rendered nothing and exited 0.
- A file that a component stopped rendering was never removed. It stayed in
  `deploy/`, and it could still deploy. Distro ran `rm -rf deploy/clusters`
  before each render to get rid of these files.
- An unknown API version loaded silently as v1alpha5.

## One graph

A v1beta1 component exports a `TaskSet`, a graph of tasks. A task declares the
paths it reads and the path it writes, and holos derives the edges of the graph
from them and from `dependsOn`. A Helm render, a Kustomize patch, a command and
the final write to `deploy/` are each a task.

A v1beta1 platform compiles every component in the same process, each in a
goroutine. It merges the TaskSets into one graph and gives each task a
canonical ID, `<component-key>:<task>`. Holos sorts the graph with Kahn's
algorithm. A task is ready when the tasks it depends on are done. Ready tasks
run in ID order with bounded concurrency. The first failure stops the render.
Each write to `deploy/` is atomic.

A platform can mix component versions. In a v1beta1 platform, each v1alpha5 or
v1alpha6 component is one opaque node in the graph, so you do not have to
migrate everything at once. A v1alpha5 or v1alpha6 platform renders as it did
before. An unknown platform `apiVersion` now fails, and so does a v1beta1
platform with a CUE error.

## Shared runs are opt-in

In v0.107.0, every task shared its run by default, and a task could opt out
with `allowDuplicates: true`. In v0.108.0 the default is the other way around.
A task runs alone on its own inputs unless it sets `dedupe: true`.

For a task that sets `dedupe: true`, holos computes an identity: a sha256 over
its kind, its options and the bytes of its inputs. For a Helm task, the input
is the digest of the chart contents, not the chart version or the repository.
The task name, the component key and the output path are not part of the
identity. In one render, tasks with the same identity share one run, and each
gets its own copy of the output. Holos keeps no shared run between renders.

A false default is safer. A chart that uses `randAlphaNum` or `genCA` makes
different output on each run, and two components that share such a run get
the same secret. Set `dedupe` where a shared run is correct, such as a Helm
render that many components run with the same values.

Here is a v1beta1 TaskSet with one Helm task that shares its run, and one
`Artifact` task that writes the result:

```cue
package holos

import core "github.com/holos-run/holos/api/core/v1beta1:core"

holos: core.#TaskSet & {
	metadata: name: "valkey"
	spec: tasks: {
		helm: {
			kind:   "Helm"
			output: "helm.gen.yaml"
			dedupe: true
			helm: {
				chart: {
					name:    "valkey"
					version: "1.4.0"
					release: "valkey"
					repository: url: "https://charts.example.com"
				}
				namespace: "valkey"
				values: maxmemory: "256mb"
				pull: dedupe:      true
			}
		}
		deploy: {
			kind: "Artifact"
			inputs: ["helm.gen.yaml"]
			artifact: path: "components/valkey/valkey.gen.yaml"
		}
	}
}
```

### The chart pull is a task

When a chart is not committed in the component's `vendor/` directory, holos
adds a task to the graph that pulls and unpacks it. You set it from CUE with
`helm: pull`. With `pull: dedupe: true`, the Helm tasks that read the same
repository URL, chart name and chart version share one pull. The author
`#Helm` wrapper sets this by default, and we recommend it. With
`pull: dedupe: false`, the default of the core `Helm` type, each Helm task
pulls its own copy. The pull has its own `dedupe`, so a chart with random
output can share its pull and still render alone.

### A user identity

Every task (except `Artifact`, which always runs alone), and the pull, takes
an `identity` string. This is an advanced control. With `dedupe: true`, two
tasks of the same kind with the same string share one run, even if their
inputs are different.

Holos cannot compute the identity of a `Command` task, or of a `Kustomize`
task that can read more than its declared inputs. Such a task can share a run
only with an `identity`. With `dedupe: true` and no `identity`, the render
fails and names the task.

## The manifest and pruning

A v1beta1 render writes `holos.manifest.json` at the root of the write-to
directory. It lists each file that holos manages. An entry holds the path, the
sha256 of the file and the component key. The entry of a v1beta1 task also
holds the task ID, and the task identity when the task can share a run. A
`tree` field is a digest over all the entries. The sidecar
`holos.manifest.json.sha256` holds the sha256 of the manifest, so you can check
it with `sha256sum -c`. Commit both files.

Pruning reads the previous manifest. After every task has succeeded, holos
deletes each file that the previous manifest lists for a selected component
and that this render did not write. Then it writes the new manifest, then the
sidecar.

- A first render, with no previous manifest, prunes nothing. A failed render
  prunes nothing and leaves the previous manifest.
- A render with `--selector` leaves the files of every other component alone.
- Holos deletes only regular files, and every delete goes through
  `os.OpenRoot`, so no path in the manifest can reach outside the write-to
  directory.
- If a stale file was changed by hand, holos still deletes it, and warns with
  the path and both digests, so you can recover it with `git checkout`.
- `--no-prune` keeps the stale files for one render. The new manifest keeps
  their entries, so the next render prunes them.

## Results on distro

Distro moved to v1beta1 in steps: first the platform, with every component
still at v1alpha6, then cert-manager, trust-manager and external-secrets as
v1beta1 TaskSets. The rendered bytes under `deploy/` did not change. The other
components stay at v1alpha6.

The last line of a render counts the shared runs. The count includes one
opaque node for each v1alpha6 component, so most of distro's tasks are not
TaskSet tasks. On v0.107.0, where every hermetic task shared by default,
distro rendered 247 tasks: 225 ran and 22 reused a run. On v0.108.0, distro
sets `dedupe: true` on its Helm render tasks only: 241 ran and 6 reused a run,
and the bytes it writes, the manifest included, are the same.

Why only 6 shared Helm runs? Distro passes each cluster's Kubernetes version
to `helm template`. The clusters run 1.37.1, 1.37.2 or 1.37.3, so a chart
renders once for each version. That is correct, because a chart may branch on
the version. With the version held constant, 12 of the 15 Helm tasks reused a
run, with the same bytes. If you expect one run for each chart, check your
Helm options for values that differ for each cluster.

We also tested pruning on distro, with holos built from `main` before the
v0.107.0 release. With no manifest present, the render took 24.0 s and wrote a
manifest of 4176 entries. A second render with no change left `git diff`
empty. When we removed a component from one cluster, the render deleted its
files and logged each one. A render of cert-manager alone on all 5 clusters,
with `-l component=cert-manager`, took 2.4 s and left the entries of every
other component byte-identical.

Distro no longer runs `rm -rf deploy/clusters`. Its CI now fails when a file
in `deploy/` is not in the manifest, because holos prunes only the files it
manages. After the move to v0.108.0, all 49 Argo CD Applications on our
marina cluster were Synced and Healthy.

## How to upgrade

Read the
[upgrade guide](https://github.com/holos-run/holos/blob/v0.108.0/doc/hugo/v1beta1/upgrade.md)
first. In short: copy the v1beta1 schemas into `cue.mod`, set the platform
`apiVersion` to `v1beta1`, import the v1beta1 author `#Platform` and key
`spec.components` by component key, remove workarounds such as
`rm -rf deploy/...`, render, and commit `holos.manifest.json` and its sidecar.
Then migrate components to TaskSets when you want, one at a time. The guide
also covers Argo CD Applications that point at the root of the write-to
directory, merge conflicts on the manifest, and the new errors.

If you already run v0.107.0, v0.108.0 breaks a platform that sets
`allowDuplicates`. The schema is closed, so the field fails CUE validation.
Remove it, and set `dedupe: true` where you want a shared run. See
[Upgrade from v0.107.0](https://github.com/holos-run/holos/blob/v0.108.0/doc/hugo/v1beta1/upgrade.md#upgrade-from-v01070).

The release notes for
[v0.107.0](https://github.com/holos-run/holos/releases/tag/v0.107.0) and
[v0.108.0](https://github.com/holos-run/holos/releases/tag/v0.108.0) list
every change. Questions are welcome in
[GitHub Discussions](https://github.com/holos-run/holos/discussions) and on
[Discord](https://discord.gg/JgDVbNpye7).
