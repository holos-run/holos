---
title: Upgrade to v1beta1
linkTitle: Upgrade
description: Move a v1alpha5 or v1alpha6 platform to v1beta1, then migrate its components one at a time.
weight: 5
---
This guide tells you how to move a platform to v1beta1.  It also tells you
what changes in `deploy/` after the upgrade, and what to commit.

## What changes

A v1beta1 platform renders in one `holos` process, as one graph of tasks.  A
v1alpha5 or v1alpha6 platform starts one `holos render component` process for
each component.  The v1beta1 render adds these features:

- **Shared runs.**  Two tasks that set `dedupe: true` and do the same work
  run one time.  Each task gets its own copy of the output.  The components
  that read one Helm chart pull and unpack it one time.
- **A manifest.**  The render writes `holos.manifest.json` and
  `holos.manifest.json.sha256` at the root of the write-to directory.  The
  manifest lists each file that holos manages.
- **Pruning.**  The render deletes each file that the previous manifest lists
  and that the render does not write again.
- **A lock.**  Two renders into one write-to directory do not write at the
  same time.
- **More checks.**  Some mistakes that rendered nothing before now fail.
  See [New errors](#new-errors).

You do not have to change all components at one time.  A v1beta1 platform
renders v1alpha5 and v1alpha6 components.  You can migrate the components one
at a time, or not at all.

{{% alert title="Note" color="info" %}}
A v1alpha5 or v1alpha6 platform still starts one process for each component.
It writes no manifest and prunes nothing.  It ignores `--no-prune`.  Two
changes apply to it too: an unknown platform `apiVersion` fails, and the
console log starts each warning with `warning: `.  See
[New errors](#new-errors).
{{% /alert %}}

## Upgrade the platform

Do these steps on a clean Git branch.  Commit the current `deploy/`
directory first, so that you can compare the output.

### Add the v1beta1 schemas

The platform needs the v1beta1 core and author schemas in its `cue.mod`.
`holos init platform v1beta1` writes them.  Do not run it in your platform.
It refuses a directory that is not empty, and with `--force` it writes over
your files.  Run it in an empty directory, then copy the schemas.

Run these commands from the root of the platform, the directory that holds
`cue.mod`:

```bash
PLATFORM="$PWD"
SCRATCH="$(mktemp -d)"
(cd "$SCRATCH" && holos init platform v1beta1)
for dir in \
  cue.mod/gen/github.com/holos-run/holos/api/core/v1beta1 \
  cue.mod/gen/github.com/holos-run/holos/api/author/v1beta1 \
  cue.mod/pkg/github.com/holos-run/holos/api/author/v1beta1
do
  mkdir -p "$PLATFORM/$dir"
  cp -R "$SCRATCH/$dir/." "$PLATFORM/$dir/"
done
rm -rf "$SCRATCH"
```

The schemas come from the `holos` binary that you run.  Use the release that
you upgrade to.

### Set the platform API version

Change `apiVersion` in `platform/typemeta.yaml`:

```yaml
kind: Platform
apiVersion: v1beta1
```

Change the import in `platform/typemeta.cue` to the v1beta1 core package:

```cue
@extern(embed)
package holos

import "github.com/holos-run/holos/api/core/v1beta1:core"

holos: core.#Platform @embed(file=typemeta.yaml)
```

### Import the v1beta1 author platform

Change the import in `platform/platform.gen.cue` to the v1beta1 author
package:

```cue
package holos

import "github.com/holos-run/holos/api/author/v1beta1:author"

holos: platform.resource

platform: author.#Platform
```

The v1alpha6 author `#Platform` makes `spec.components` a list.  The v1beta1
author `#Platform` makes it a struct.  Each key of the struct is a
*component key*.  See [`Platform`]({{< relref "./api/core.md#Platform" >}}).

### Use component keys

The component key names one instance of a component in the platform.  You
already write it, as the key of `platform: components:`.  v1alpha6 drops the
key.  v1beta1 keeps it.

A platform that renders one component on each cluster uses the same path
more than one time.  Give each instance its own key, such as
`<cluster>:<name>`:

```cue
for CLUSTER in clusters for C in clusterRegistry[CLUSTER.name] {
	platform: components: "\(CLUSTER.name):\(C.name)": {
		name: C.name
		path: "components/\(C.component)"
		parameters: C.parameters & {clusterName: CLUSTER.name}
		labels: {
			cluster:   CLUSTER.name
			component: C.name
		}
	}
}
```

The key must be unique in the platform.  It can hold colons and slashes.  It
must not be empty.  It must be valid UTF-8 and must not hold a control
character.  The key `holos.internal` is reserved.

Holos uses the key in these places:

- The ID of each task: `<component key>:<task name>`, such as
  `marina:cert-manager:helm`.
- The `component` field of each entry in `holos.manifest.json`.
- The messages of the render.

A platform with one instance of each path can use the path as the key.

### Remove the workarounds

Scripts often delete generated files before a render, so that old files go
away.  An example is `rm -rf deploy/clusters`.  Remove such lines before the
first render.  The render prunes old files itself, and the workaround causes
problems:

- It hides the warning about a file that you edited by hand.
- With `--selector`, it deletes the files of the components that the render
  does not select.
- If it deletes `holos.manifest.json`, the next render prunes nothing.

### Check the Argo CD Applications

The render writes `holos.manifest.json` into the write-to directory.  An
Argo CD Application whose path is the write-to directory reads it.  Change
such Applications before you push the first render.  See [Argo CD](#argo-cd).

### Render and commit

The first render has no previous manifest, so it prunes nothing.  Holos
never prunes a file that no manifest lists.  A file that was stale before
the upgrade stays in `deploy/` until you delete it.  Start with a clean
tree:

1. Delete the generated directories, such as `deploy/clusters`.  Keep files
   in `deploy/` that holos does not write.
2. Render the platform:

   ```bash
   holos render platform
   ```

3. Do a check of the changes with `git status` and `git diff deploy/`.  A
   file that the render does not write again shows as deleted.
4. Commit the platform, the new schemas, `deploy/holos.manifest.json` and
   `deploy/holos.manifest.json.sha256`.

The render ends with these lines:

```text
wrote deploy/holos.manifest.json: 4176 entries, tree <hex>
rendered platform: 246 tasks, 224 ran, 22 reused a run, in 24s
```

To find files in `deploy/` that the manifest does not list, use the check in
[Find unmanaged files](#find-unmanaged-files).

## Components of an older version

A component without a `typemeta.yaml` is a v1alpha5 component.  A v1beta1
platform renders it as before, but warns one time for all such components:

```text
warning: 2 components have no typemeta.yaml: rendering as v1alpha5: components/delta, components/gamma; add typemeta.yaml with the component's apiVersion to silence this
```

To stop the warning, add a `typemeta.yaml` to each component.  For a
v1alpha6 component:

```yaml
kind: BuildPlan
apiVersion: v1alpha6
```

A v1alpha5 or v1alpha6 component in a v1beta1 platform is one node of the
graph.  Holos does not see its steps, so it never shares a run.  Its entries
in the manifest name the component key only.  Holos prunes its files as it
prunes the files of a v1beta1 component.

{{% alert title="Note" color="info" %}}
One process holds all components until the render ends.  The peak memory
increases with the size of the platform.  A platform of 45 components on five
clusters needs about 1.4 GB.
{{% /alert %}}

## Migrate a component to a TaskSet

A v1beta1 component exports a
[`TaskSet`]({{< relref "./api/core.md#TaskSet" >}}), not a `BuildPlan`.  A
TaskSet is a graph of [tasks]({{< relref "./api/core.md#Task" >}}), keyed by
task name.  Holos finds the edges from the `inputs` and `output` of each
task, and from `dependsOn`.

The example in this section is the cert-manager component of
holos-run/distro.  Distro moves cert-manager, trust-manager and
external-secrets to v1beta1, and keeps its other components at v1alpha6.

### Add the type meta files

Add `typemeta.yaml` to the component directory:

```yaml
kind: TaskSet
apiVersion: v1beta1
```

Holos reads this file to choose how to load the component.  The CUE must
agree with it, so make the CUE read the same file.  Add `typemeta.cue`:

```cue
@extern(embed)
package holos

import "encoding/json"

holos: _ @embed(file=typemeta.yaml)

holos: {
	_buildContext: string | *"{}" @tag(holos_build_context, type=string)
	buildContext: json.Unmarshal(_buildContext)
}
```

The component must declare the `holos_build_context` tag one time, in a file
of its package.  Without the tag, the render fails:

```text
could not compile component example: could not load cue instance: component/v1beta1/load.go:32: no tag for "holos_build_context"
```

### Add v1beta1 author wrappers

`holos init platform v1alpha6` writes `schema.cue` at the root of the
platform.  It defines `#Kubernetes`, `#Kustomize` and `#Helm` from the
v1alpha6 author package.  These wrappers make a `BuildPlan`.  A component
that uses them stays at v1alpha6.

To use the v1beta1 author types beside them, add wrappers with other names.
This file adds `#KubernetesV1beta1`, as the v1beta1 platform template does
for `#Kubernetes`:

```cue
package holos

import beta "github.com/holos-run/holos/api/author/v1beta1:author"

#ComponentConfigV1beta1: beta.#ComponentConfig & {
	Name:      _Tags.component.name
	Path:      _Tags.component.path
	Resources: #Resources

	if _Tags.component.labels != _|_ {
		Labels: _Tags.component.labels
	}
	if _Tags.component.annotations != _|_ {
		Annotations: _Tags.component.annotations
	}
}

#KubernetesV1beta1: close({
	#ComponentConfigV1beta1
	beta.#Kubernetes
})
```

A migrated component then exports the TaskSet of the wrapper:

```cue
package holos

Component: #KubernetesV1beta1 & {
	Resources: ConfigMap: example: metadata: name: "example"
}
holos: Component.TaskSet
```

Add `#HelmV1beta1` and `#KustomizeV1beta1` the same way if you need them.

### Select the schema in shared files

Some platforms put shared CUE in a parent directory, such as
`components/component.cue`.  CUE loads that file into each component.  If
the file sets `holos` to a v1alpha6 `#BuildPlan`, a component cannot become
a TaskSet.

Select the schema by an API version that each component sets.  Use an index
into a struct, as distro does:

```cue
// ComponentAPIVersion is the holos API version of the component.
ComponentAPIVersion: *"v1alpha6" | "v1beta1"

_ComponentSchema: {
	v1alpha6: core.#BuildPlan & {kind: "BuildPlan"}
	v1beta1: beta.#TaskSet & {kind: "TaskSet"}
}

holos: _ComponentSchema[ComponentAPIVersion] & {
	apiVersion:   ComponentAPIVersion
	buildContext: BuildContext
	metadata:     ComponentMetadata
}
```

Here `core` is `api/core/v1alpha6` and `beta` is `api/core/v1beta1`.

{{% alert title="Warning" color="warning" %}}
Do not select the schema with two `if` blocks.  Distro tried this first.
With the `if` blocks, the definition is not closed, so CUE accepts all
fields.  A mistake such as `holos: spec: bogus: 1` passes in silence.  A
component whose CUE disagrees with its `typemeta.yaml` also passes.  The
index keeps the definition closed, so both fail.
{{% /alert %}}

Then set the version in each migrated component from its `typemeta.yaml`.
CUE cannot read a file in a child directory from the parent, so each
component embeds its own file.  Distro's
`components/cert-manager/typemeta.cue` is:

```cue
@extern(embed)
package holos

_TypeMeta:           _ @embed(file=typemeta.yaml)
ComponentAPIVersion: _TypeMeta.apiVersion
```

Distro declares the `holos_build_context` tag in `components/component.cue`,
so this file does not declare it again.  `typemeta.yaml` stays the one place
that sets the version.

### Map the BuildPlan to tasks

The mapping is mechanical:

| v1alpha6 BuildPlan | v1beta1 TaskSet |
|--------------------|-----------------|
| A generator (`Resources`, `Helm`, `File`) | A task of the same kind, with the same `output`. |
| A transformer (`Kustomize`, `Join`, `Command`) | A task of the same kind, with the same `inputs` and `output`. |
| A validator | A `Command` task with `inputs` and no `output`.  The `Artifact` task gets a `dependsOn` edge to it. |
| The `artifact:` path | An `Artifact` task, with the final output as its input and `artifact: path:`. |

A task name is an RFC 1123 label: lowercase letters, digits and hyphens.  It
starts and ends with a letter or a digit.

Distro's v1alpha6 components call a helper, `#HelmArtifact`, which gives
one artifact.  For v1beta1, distro adds `#HelmTasks` in
`components/taskset.cue`.  It takes the same parameters.  It gives the tasks
`helm`, `resources` and `kustomize` when necessary, `slice` and `deploy`:

```cue
#HelmTasks: {
	chart: beta.#Chart
	values: {...}
	namespace:   string
	enableHooks: bool | *false
	resources:   #Resources
	patches: [...#KustomizePatch]

	let HasResources = len(resources) > 0
	let Kustomized = HasResources || len(patches) > 0
	let SliceInput = [if Kustomized {"kustomize-output.yaml"}, "helm-output.yaml"][0]

	tasks: {
		helm: {
			kind:   "Helm"
			output: "helm-output.yaml"
			dedupe: true
			"helm": {
				"chart":       chart
				"values":      values
				"namespace":   namespace
				"enableHooks": enableHooks
				kubeVersion:   "v\(Cluster.kubernetesVersion)"
				pull: dedupe:  true
			}
		}
		if HasResources {
			"resources": {
				kind:        "Resources"
				output:      "resources.yaml"
				"resources": resources
			}
		}
		if Kustomized {
			kustomize: {
				kind: "Kustomize"
				inputs: ["helm-output.yaml", if HasResources {"resources.yaml"}]
				output: "kustomize-output.yaml"
				"kustomize": kustomization: {
					"resources": inputs
					"patches":   patches
				}
			}
		}
		slice: {
			kind: "Command"
			inputs: [SliceInput]
			output: OutputDir
			command: args: ["holos", "kubectl-slice", "--skip-non-k8s", "-f", "\(BuildContext.tempDir)/\(SliceInput)", "-o", "\(BuildContext.tempDir)/\(OutputDir)"]
		}
		deploy: {
			kind: "Artifact"
			inputs: [OutputDir]
			artifact: path: OutputDir
		}
	}
}
```

The `helm` task sets `dedupe: true`, so two clusters that render the chart
with the same values run `helm template` one time, and `pull: dedupe: true`,
so the components that read one chart pull and unpack it one time.  See
[Shared task runs](#shared-task-runs).  The `slice` task is a
[`Command`]({{< relref "./api/core.md#Command" >}}) that runs
`holos kubectl-slice`.  It writes one file for each resource into a
directory.  The `deploy` task is an
[`Artifact`]({{< relref "./api/core.md#Artifact" >}}).  It writes that
directory to `deploy/`.

Each component changes one line.  This line:

```cue
holos: spec: artifacts: [(#HelmArtifact & {...}).artifact]
```

becomes this line:

```cue
holos: spec: tasks: (#HelmTasks & {...}).tasks
```

The v1beta1 author `#Helm` writes one `<Name>.gen.yaml` file through a
Kustomize task.  If your platform writes one file for each resource, write
the tasks against the core `#TaskSet`, as distro does.

To see the TaskSet of a component, run `holos show buildplans`.  It prints a
TaskSet for a v1beta1 component.

### Run the checks

Render the platform.  Holos does two checks on each v1beta1 component before
it renders it:

- The `apiVersion` and `kind` that the component exports must be equal to
  the values in its `typemeta.yaml`.
- The TaskSet must have only the fields of the TaskSet type.

A component that fails a check stops the render.  See
[New errors](#new-errors) for the messages.  Then compare `deploy/` with
`git diff`.  A correct migration writes the same files.

## Shared task runs

A task shares its run only when it asks to.  Set `dedupe: true` on a task to
share one run with every task of the same identity in the render.  The
default is `false`: the task runs alone on its own inputs.

In one render, holos calculates an *identity* for each task that sets
`dedupe: true`.  The identity is a sha256 over the kind of the task, its
options and the bytes of its inputs.  Tasks with the same identity share one
run.  The task name, the component key and the output path are not part of
the identity.  Holos keeps nothing between renders.

A `Helm` task uses the digest of the chart contents, not the chart version
or repository.

```cue
helm: {
	kind:   "Helm"
	output: "helm-output.yaml"
	dedupe: true
	helm: {...}
}
```

The author `#Helm` wrapper has a `Dedupe` field for its `helm` task.  It is
`false` by default.

These tasks never share a run:

- A task with `dedupe: false`, the default.
- An `Artifact` task.  Each one writes its own path.
- A v1alpha5 or v1alpha6 component.
- Some rare cases: a `Helm` task whose chart holds a file that is not a
  regular file, such as a symlink, and a task whose options hold a number
  that holos cannot hash exactly, such as `1.0` or an integer larger than
  2^53.

A `Command` task, and a `Kustomize` task that can read more than its
declared inputs, are not hermetic, so holos cannot calculate their identity.
A command can read any file or the network.  For a Kustomization, holos
allows a fixed list of fields, with local paths only.  A remote resource, a
`../` path, `helmCharts`, a plugin field or an unknown field makes the task
not hermetic.  Such a task with `dedupe: true` and no `identity` fails the
render:

```text
component x: task slice: dedupe is true, but kind Command is not hermetic: set identity to share its run, or set dedupe to false
```

Leave `dedupe` false on a `Command`, such as distro's `slice` task, which
runs `holos kubectl-slice`.

### Upgrade from v0.107.0

holos v0.107.0 shared the run of every task with the same identity, unless
the task set `allowDuplicates: true`.  The field `allowDuplicates` is gone,
with no alias.  The schema is closed, so a platform that still sets it fails
CUE validation.  Remove `allowDuplicates: true`, and set `dedupe: true` on
each task that should share its run, such as a `Helm` task.  A task without
`dedupe: true` now runs alone, so a render may count more runs than before.
The bytes it writes do not change.

### The chart pull

When the chart of a `Helm` task is not committed in the component's
`vendor/<version>/<chart>` directory, holos adds a pull task that pulls the
chart, unpacks it and copies it there.  The pull task is not in the TaskSet.
Its ID is `holos.internal:pull-<chart>-<digest>`.  Set it from CUE with the
`pull` field of the helm options:

```cue
helm: {
	kind:   "Helm"
	output: "helm-output.yaml"
	helm: {
		chart: {...}
		pull: dedupe: true
	}
}
```

- `pull: dedupe: true` shares one pull task among the `Helm` tasks that pull
  the same repository URL, chart name and chart version.  The chart is pulled
  and unpacked one time, into the chart cache, which later renders reuse.
  This is recommended.  The author `#Helm` wrapper sets it by default.
- `pull: dedupe: false`, the default of the core `Helm` type, gives each
  `Helm` task a pull task of its own, which pulls and unpacks its own copy
  in a temporary directory beside the chart cache, then removes it.

The `helm template` render is a separate task with its own `dedupe`.  The
pull and the render do not depend on each other's setting.

### A user identity

Set `identity` on a task to name it for dedupe in place of the identity
that holos calculates.  This is an advanced control.  With `dedupe: true`,
two tasks of the same kind with the same `identity` share one run, even if
their inputs are different.  Build the string in CUE in any way, for example
from the chart name and a digest of the values.  Tasks of different kinds
never share a run, even with the same string.  The manifest records the
string as the identity of the task's files.

A `Command` task, or a `Kustomize` task that is not hermetic, can share a
run only with `identity` set.

The author `#Helm` wrapper has an `Identity` field for its `helm` task.

The `pull` field takes an `identity` too.  With `pull: dedupe: true`, the
`Helm` tasks with the same pull identity share one pull task, even for two
different charts.  The pull uses the chart and the repository credentials
of the task whose canonical ID sorts first, the owner, for every task that
shares it.  Holos copies the chart into the vendor directory of each task
that reads the same repository URL, chart name and version as the owner.  A
task with another chart renders the owner's chart from the chart cache for
that render, and holos writes nothing to its vendor directory, so a later
render without the identity pulls its own chart.

Without `dedupe: true`, `identity` has no effect.  Holos does not warn about
it.

### Charts with random output

Some charts make different output on each run.  They use template functions
such as `randAlphaNum` or `genCA`.  If two tasks share a run of such a chart,
the components get the same secret.  Leave `dedupe` false on the task.  The
chart pull can still dedupe.

### Values that are different for each cluster

A value that is different for each cluster stops tasks from sharing a run.
An example is `kubeVersion`, which distro sets from the Kubernetes version of
each cluster.  Two clusters on different versions run the chart two times.
Examine such values if you expect one run for each chart.

### See the shared runs

The last line of the render counts the shared runs:

```text
rendered platform: 246 tasks, 224 ran, 22 reused a run, in 24s
```

The first number counts each task, one node for each v1alpha5 or v1alpha6
component, and each pull task.  To see which task uses which run, render
with `--log-level debug`:

```text
task treasury:cert-manager:helm reused the run of task cartography:cert-manager:helm
task marina:cert-manager:slice runs alone: dedupe is false
```

## The manifest and its sidecar

The render writes two files at the root of the write-to directory:

- `holos.manifest.json` lists each file that holos manages.  An entry holds
  the path, the sha256 of the file and the component key.  The entry of a
  v1beta1 task also holds the task ID.  It holds the task identity only if
  the task can share a run.  For example, the files of distro's `slice`
  Command have no identity.  The `tree` field is a digest over all the
  entries.  See [`Manifest`]({{< relref "./api/core.md#Manifest" >}}).
- `holos.manifest.json.sha256` holds the sha256 of the manifest, in the
  form of `sha256sum`.

Commit the two files.  Pruning reads the previous manifest.  Without it, the
next render is a first render and prunes nothing.

### Verify the files

The sidecar checks the bytes of the manifest only.  It does not check the
files on disk:

```bash
cd deploy
sha256sum -c holos.manifest.json.sha256
```

To check each file on disk against the manifest, run:

```bash
cd deploy
jq -r '.entries[] | "\(.digest.sha256)  \(.path)"' holos.manifest.json | sha256sum -c --quiet
```

To calculate the tree digest from disk, run this command.  Compare the
result with the `tree` field:

```bash
cd deploy
jq -j '.entries[].path + "\u0000"' holos.manifest.json | xargs -0 sha256sum | sha256sum
```

After a render with `--selector`, the tree can describe the recorded
contents of the other components, not the disk.

### Find unmanaged files

Holos prunes only the files that a manifest lists.  To find files in
`deploy/` that Git knows or sees and that the manifest does not list, run
this command in `deploy/`:

```bash
comm -23 \
  <(git ls-files -co --exclude-standard . | grep -v '^holos.manifest.json' | sort) \
  <(jq -r '.entries[].path' holos.manifest.json | sort)
```

Examine each file that it prints.  Delete the files that the platform does
not render.

### Merge conflicts

Two pull requests that both change `deploy/` both change the manifest.  Git
shows a conflict in `holos.manifest.json` and its sidecar.  Do not edit the
manifest by hand.  A manifest with conflict markers fails the next render.
Do not delete the manifest: holos then does not prune the files that it
lists.

Each side of the conflict lists files that the other side does not list.
Render one time with each side, so that each render prunes what its side
lists.  Do these steps while the merge is not complete:

1. Resolve the conflicts in the CUE files.
2. Take the two manifest files from your side, then render with no
   `--selector`:

   ```bash
   git checkout --ours deploy/holos.manifest.json deploy/holos.manifest.json.sha256
   holos render platform
   ```

3. Take the two manifest files from the other side, then render again:

   ```bash
   git checkout --theirs deploy/holos.manifest.json deploy/holos.manifest.json.sha256
   holos render platform
   ```

4. Add the results and complete the merge:

   ```bash
   git add deploy/
   git commit
   ```

Then run the check in [Find unmanaged files](#find-unmanaged-files).

To hide the manifest diff in GitHub pull requests, mark it as generated in
`.gitattributes`:

```text
deploy/holos.manifest.json linguist-generated
deploy/holos.manifest.json.sha256 linguist-generated
```

## Pruning

After all tasks succeed, holos writes the rendered files, then deletes each file that the previous manifest
lists for a selected component and that this render does not write.  Then it
removes the directories that are empty.  A render in which a task fails writes and prunes nothing.  The
last line counts the pruned files:

```text
rendered platform: 246 tasks, 224 ran, 22 reused a run, pruned 3 stale files, in 24s
```

Holos prunes a file also if you edited it by hand.  It writes a warning with
the two digests:

```text
warning: pruned stale file .../deploy/clusters/shipyard/components/hello/service-hello.yaml of component shipyard:hello, which was changed by hand: sha256 f1995cbd..., recorded bf2bf5e8...; recover it with git checkout
```

Holos deletes only regular files that a manifest lists.  It does not delete
a file that it did not write.  It does not follow a symlink.

### Render some components

`--selector` (`-l`) selects components by their labels.  The render prunes
only the files of the selected components.  The entries of the other
components go into the new manifest without a change:

```bash
holos render platform -l component=cert-manager
```

A component that you remove from the platform is not selected.  Only a
render with no `--selector` prunes its files.

A component with `spec.disabled` is selected and writes nothing, so holos
prunes its files.

### Keep the stale files for one render

`--no-prune` keeps the stale files for one render.  The new manifest keeps
their entries, so the next render without the flag prunes them:

```text
rendered platform: 246 tasks, 224 ran, 22 reused a run, kept 1 stale file (--no-prune), in 24s
```

A kept file that you edited by hand gives a warning immediately.  The next
render does not give the warning again:

```text
warning: kept stale file <path> of component <key>, which was changed by hand: sha256 <hex>, recorded <hex>; the next render without --no-prune deletes it
```

### The lock

A v1beta1 render locks the write-to directory after the components compile.
It holds the lock until it writes the sidecar.  The lock is a `flock` on the
directory itself, so it makes no file.  The kernel releases it when the
process stops, so the lock cannot become stale.

A second render waits, and tells you one time:

```text
waiting for another holos process to release the lock on write-to directory <dir>
```

After 10 minutes, the second render fails.  Run `lsof <dir>` to find the
process that holds the lock.

- On a file system that refuses `flock`, such as some NFS mounts, holos
  renders without a lock and writes a warning:
  `could not lock write-to directory <dir>, rendering without a lock`.
- On Windows, holos takes no lock.

`holos render component` writes no manifest, prunes nothing and takes no
lock.

## Argo CD

An Argo CD Application with a directory source reads each `.json` and
`.yaml` file in its path.  If its path is the write-to directory, Argo CD
reads `holos.manifest.json` as a resource.  This is true with or without
`recurse: true`.  The manifest is not a Kubernetes resource, so the sync
fails.

Point each Application at the directory of one component.  Distro does this:

```cue
path: "holos/deploy/clusters/\(Cluster.name)/components/\(C.name)"
```

If an Application must sync the write-to directory, exclude the manifest:

```yaml
source:
  path: deploy
  directory:
    recurse: true
    exclude: holos.manifest.json
```

## New errors

These mistakes now stop the render.  Before, some of them rendered nothing
and exited 0.

### All platforms

**An unknown platform API version.**  This applies to v1alpha5 and v1alpha6
platforms too:

```text
platform/typemeta.yaml: unsupported apiVersion "v1alpha9": supported versions are v1alpha5, v1alpha6, v1beta1
```

The default `console` log format also starts each warning with
`warning: `, for all commands.  The `text` and `json` formats do not change.

### v1beta1 platforms

**A platform with a CUE error (bottom).**  Holos validates the full platform,
also the fields that `holos` does not export.  A conflict fails with the CUE
error and its positions:

```text
_components.app.name: conflicting values "other" and "app"
```

An empty platform, or a selector that selects nothing, still succeeds.

**A list in `spec.components`.**  The platform still imports the v1alpha6
author `#Platform`.  Import the v1beta1 author `#Platform`.  See
[Import the v1beta1 author platform](#import-the-v1beta1-author-platform).
If `platform/typemeta.cue` still imports the v1alpha6 core package, the
message is:

```text
spec.components is a list, the v1alpha6 author #Platform shape; a v1beta1 platform keys each component by its component key: import the author/v1beta1 #Platform (see Import the v1beta1 author platform in the v1beta1 upgrade guide)
spec.components is a list at:
    .../cue.mod/gen/github.com/holos-run/holos/api/core/v1alpha6/types_go_gen.cue:473:14
    .../cue.mod/gen/github.com/holos-run/holos/api/core/v1alpha6/types_go_gen.cue:473:2
    .../cue.mod/pkg/github.com/holos-run/holos/api/author/v1alpha6/definitions.cue:13:9
    .../platform/platform.gen.cue:8:8
```

If it imports the v1beta1 core package, CUE gives the conflict:

```text
holos.spec.components: conflicting values [for _, x in components {x}] and {[string]:#Component} (mismatched types list and struct)
```

**A component whose type meta disagrees with `typemeta.yaml`.**

```text
could not compile component x: component components/x: components/x/typemeta.yaml declares apiVersion v1beta1 and kind TaskSet, but the component exports holos.apiVersion v1alpha6 (components/x/x.cue:4:2) and holos.kind BuildPlan (components/x/x.cue:5:2)
```

A component without `typemeta.yaml` that exports a v1beta1 TaskSet also
fails.  The message says `components/x/typemeta.yaml is missing, so holos
loads apiVersion v1alpha5 and kind BuildPlan`.  Add the file.

**An unknown field in a TaskSet.**  Usually the TaskSet is closed by
`core.#TaskSet`, so CUE finds the field:

```text
could not compile component new: holos.spec.artifacts: field not allowed
holos.spec.artifacts: field not allowed:
    components/new/new.cue:7:14
```

If the TaskSet is not closed, holos finds the field.  A name that differs
only in case gives a hint:

```text
could not compile component x: component components/x: holos.spec.artifacts: unknown field "artifacts" in TaskSetSpec (components/x/x.cue:7:8)
component components/x: holos.Spec: unknown field "Spec" in TaskSet (did you mean "spec"?) (components/x/x.cue:6:2)
```

**An unknown field in a component of the platform.**  The first release after
v0.109.1 refuses it.  An older one ignores it.  Remove the field, or put it in
`parameters` or `annotations`:

```text
holos.spec.components.app.owner: unknown field "owner" in Component (platform/platform.cue:9:3)
```

If the platform is closed by `core.#Platform`, CUE finds the field.  To set
`policyMode` there, [add the schemas](#add-the-v1beta1-schemas) of that release.

Run `holos render platform --help` for a summary of the counts, the
manifest, pruning and `--no-prune`.
