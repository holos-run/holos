# Identity: Task Identity and Dedupe

This chapter specifies the identity of a v1beta1 task, and how the
platform-wide DAG of [rendering.md](rendering.md) uses it to run tasks with
the same inputs once.  Two tasks with the same identity give the same
output, so one run serves both: a Helm chart that three components render
with the same values runs `helm template` once.  One different value gives a
different identity, and thus two runs.  The decisions
([I1](#i1-identity-encoding)–[I8](#i8-relation-to-workflow-tasks)) are cited
as `identity.md#i1-identity-encoding` and so on.  The chapter builds on
[schema.md](schema.md) decision [D3](schema.md#d3-task-naming-and-namespacing)
(canonical task IDs) and on [rendering.md](rendering.md) steps 2 to 4.
[manifest.md](manifest.md) records the identity of the task that produced
each rendered file.

## Before: one run per task

As first designed, the platform DAG shares only the chart pull: Step 3
synthesizes one vendor task for each distinct
`(repository.url, chart.name, chart.version)`
([R6](rendering.md#r6-shared-vendor-task-identity)).  The `helm template`
render after the pull still runs once for each component, even when every
input is the same.  This is the usual case on a real platform: a
distribution renders cert-manager, trust-manager and external-secrets with
the same values on every cluster.  Step 2 namespaces every store key by
component, so no output can cross a component boundary, and
[step 6](rendering.md#step-6-the-result) left content-addressed sharing to a
later design.  This chapter is that design, for one render.

## The identity

### I1: Identity encoding

**Decision: the identity of a task is the lowercase hex sha256 over the
RFC 8785 JSON Canonicalization Scheme (JCS) form of the object
`{kind, options, inputs}`.**

```json
{
  "kind": "Helm",
  "options": {"chart": {"name": "valkey", "release": "valkey"}, "namespace": "valkey", "values": {"maxmemory": "256mb"}},
  "inputs": [{"name": "chart", "digest": "d97273caedbbd25eb5d831f9e9e2473ca612ba62498977ac643ee51e1920b5b2"}]
}
```

- `kind` is the task's `kind`.
- `options` is the task's kind-specific config object (`resources`, `helm`,
  `file`, `kustomize` or `join`), after the rules of
  [I4](#i4-options).
- `inputs` is the list of name and digest pairs of [I2](#i2-inputs).  Each
  digest is lowercase hex sha256.

Nothing else is part of the identity.  The task name, the component key and
path, `dependsOn` and the `output` store path say where a task sits in the
graph and where its output goes, not what the output is, so two components
whose tasks differ only in those fields share one run.

JCS fits here because the identity is internal: nobody reads or diffs it,
and a published canonical form with tested libraries is better than a
format of our own.  The manifest, which people do diff, is not JCS; see
[manifest.md F2](manifest.md#f2-byte-format).

### I2: Inputs

**Decision: each input is a pair of name and digest.  Every file that a task
reads from disk is an input.**

A pair, not a digest alone, because a Kustomization refers to its inputs by
name: two Kustomize tasks with the same input bytes under different names
can give different output.

| Kind | Inputs | Name | Digest |
| -- | -- | -- | -- |
| `Resources` | none | | |
| `Helm` | the chart | `chart` | the chart digest of [I3](#i3-the-chart-digest) |
| `File` | its `source` | the `source` path as written | sha256 of the file's bytes |
| `Kustomize` | each declared input | the store path as declared | sha256 of the bytes, or the tree digest of a directory |
| `Join` | each declared input | the store path as declared | sha256 of the bytes, or the tree digest of a directory |

The pairs keep the order in which the task declares its `inputs`.  `Join`
output depends on that order; `Kustomize` output does not, but sorting them
would buy only a rare extra share.

The name is the store path as the component declares it, not the canonical
store key `<component>:<store-path>` of
[step 2](rendering.md#step-2-collect-tasksets-and-merge-into-one-dag).  The
canonical key holds the component key, so no two component instances could
ever share a run.  This is why the digest matters for a `File` task: its
`source` is a path relative to its own component, so two components can both
read `config.yaml` with different bytes.  The names are equal, the digests
differ, and the two tasks run apart.  A test covers this case.  Two
instances of one component path, such as one per cluster, read the same file
and get the same digest, as they should.

A directory input's digest is its tree digest: the sha256 over the sorted
lines `<hex>  <path>\n`, one for each file, with each path relative to the
input directory.  This is the form of the manifest's `tree`
([manifest.md F5](manifest.md#f5-tree-digest)), and of Go's dirhash Hash1
printed as hex.

### I3: The chart digest

**Decision: a chart's digest is the tree digest of the unpacked chart
directory, the directory that `helm template` reads.**

The walk starts at the chart root: the cache path that the shared vendor
task of [step 3](rendering.md#step-3-deduplicate-helm-chart-vendoring)
fills, or the chart committed inside the module.  The pulled `.tgz` archive
and the `<path>.lock` directory of `onceWithLock` are next to the chart
root, not in it, so neither is hashed.  A subchart archive under the
chart's own `charts/` directory is chart content: `helm template` reads it,
so it is hashed like any other file.  Two charts that differ only in a
subchart get different digests.

The chart digest replaces `chart.version` and `chart.repository` in the
identity ([I4](#i4-options)).  A tag can be pushed again with different
content, and a committed chart has no repository, so the content is the
only reliable name.  `repository.auth` can hold a literal password, and it
is never part of the identity; Step 3 already keeps credentials out of the
pull key.

The walk does not follow symlinks.  A chart that holds a symlink or any
other file that is not a regular file makes its task run alone
([I6](#i6-tasks-that-run-alone)).

### I4: Options

**Decision: options are the kind-specific config object as the JSON export
of the component's CUE value holds it, decoded with `UseNumber`.  A `Helm`
task's options leave out `chart.version` and `chart.repository`.**

Options come from the JSON that CUE exports for the TaskSet, not from the
Go structs it decodes into, so a field that CUE did not export is absent
rather than a zero value.  Two TaskSets
that differ only in whether a default was written out run apart; that costs
a share, never correctness.

Values come from CUE through JSON.  Decoded into `any`, every number becomes
a `float64`, so `9007199254740993` and `9007199254740992` decode to the same
value and two tasks would share a run while their charts render different
output.  Holos decodes the options with `json.Decoder.UseNumber`, which
keeps the text of each number, and hashes them with a tested JCS library.
JCS writes every number in its IEEE 754 double form (RFC 8785
section 3.2.2.3), so canonicalizing would make the same two numbers collide
again.  Holos therefore hashes a number only when its JSON text is already
its JCS form.  Any other number, such as an integer past 2^53 or `1.0`,
makes the task run alone ([I6](#i6-tasks-that-run-alone)), and the debug log
says which number did.  No two distinct option texts give one identity.

## Dedupe at dispatch

### I5: Computed at dispatch, shared by a singleflight

**Decision: holos computes a task's identity when it dispatches the task,
from the actual input bytes, after the chart pull.  A memo keyed by the
identity, kept for the whole render, shares one run among the tasks that
have it.**

The memo is a singleflight in the general sense, not
`golang.org/x/sync/singleflight`, which forgets a key as soon as its call
returns: a task dispatched after a run has finished must still find it.

```mermaid
flowchart TB
  ready[Task is ready] --> skip{Kind or field says run alone? I6}
  skip -->|yes| run[Run the task]
  skip -->|no| hash[Hash kind, options and input digests]
  hash -->|chart or number rule, I3 and I4| run
  hash --> seen{Same identity running or done?}
  seen -->|yes| share[Wait, then copy the shared output]
  seen -->|no| run2[Run, and share the output]
```

1. A worker pops the task from the ready queue
   ([R7](rendering.md#r7-deterministic-ordering)).  If its kind or fields
   make it run alone ([I6](#i6-tasks-that-run-alone): `Command`,
   `Artifact`, `allowDuplicates`, or a Kustomization that fails the check),
   the worker runs it as before.
2. Holos reads the input bytes and computes the identity.  The store inputs
   exist, because their producers are predecessors.  The chart is on disk,
   because the shared vendor task of
   [step 3](rendering.md#step-3-deduplicate-helm-chart-vendoring) is a
   predecessor of every `Helm` task that pulls; the pull stays the step
   before the hash.  Two cases are found only here, while hashing: a chart
   with a file that is not regular ([I3](#i3-the-chart-digest)) and a
   number not in its JCS form ([I4](#i4-options)).  Either stops the hash,
   and the task runs alone.
3. The first task with an identity runs.  A task whose identity is running
   waits for that run, and a task whose identity has finished in this render
   takes the result at once.  Holos keeps each result until the render ends.
   A waiting task selects on the render's context as well as on the run, so
   the cancellation of [R8](rendering.md#r8-failure-semantics) releases it.
4. When the run succeeds, holos copies the output into the store key of
   each task that shares it.  The store shares `[]byte`, so an alias would
   let a later task that changes one component's bytes change another's.
   A directory output is copied file by file.
5. When the run fails, each task that waits on it fails too, and
   [R8](rendering.md#r8-failure-semantics) fails the render naming the
   canonical ID of the task that ran.

Each component keeps its own nodes and store keys, so step 2 and
[D1](schema.md#d1-edge-derivation) hold as written.  Tasks with the same
identity share one run, not one node.  Holos cannot merge them when it
builds the graph, because the chart content is not known before the pull.

A task that waits holds its worker.  The run it waits on already holds
another worker, so waiting cannot deadlock.

The debug log names each task that shared a run and the task that ran it.
One info line at the end of a render gives the tasks run, the tasks shared
and the time.

### I6: Tasks that run alone

**Decision: `Command` tasks, `Artifact` sinks, `Kustomize` tasks that are
not provably hermetic, and tasks with `allowDuplicates: true` never share a
run.**

- **`Command`** is not hermetic.  It runs any program, which can read any
  file and the network.
- **`Kustomize`** shares a run only when holos can see that it reads
  nothing but its declared inputs and `files`.  The check is an allowlist:
  - Every top-level field of the Kustomization is one of `apiVersion`,
    `kind`, `metadata`, `resources`, `components`, `crds`, `namespace`,
    `namePrefix`, `nameSuffix`, `labels`, `commonLabels`,
    `commonAnnotations`, `images`, `replicas`, `patches`,
    `patchesStrategicMerge`, `patchesJson6902`, `configMapGenerator`,
    `secretGenerator`, `generatorOptions`, `replacements` or
    `sortOptions`.
  - Every path that those fields name — each entry of `resources`,
    `components` and `crds`, and each file reference inside `patches`,
    `patchesStrategicMerge`, `patchesJson6902`, the generators' `files`
    and `envs`, and `replacements` — is one of the task's declared inputs
    or a key of its `files`, or a path under one, written as a clean
    relative path: no scheme, no `//`, no `..` element and no leading `/`.
    Inline patch content is not a path.

  Anything else runs alone: a remote `resources:` or `components:` entry
  (an `https://` or git URL), a `../` path, `helmCharts`, the plugin
  fields `generators`, `transformers` and `validators`, `openapi`,
  `configurations`, and any field not in the list, including fields that
  later kustomize releases add.
- **`allowDuplicates: true`** is the author's opt-out
  ([schema.md D6](schema.md#d6-booleans-default-to-false)).  Charts that
  use `randAlphaNum` or `genCA` give different output on each run, and
  sharing would make the output of several components the same.
- **`Artifact`** sinks write platform-global paths, which step 2 keeps
  unique, so there is nothing to share.

[I3](#i3-the-chart-digest) and [I4](#i4-options) add two more cases: a chart
with a file that is not regular, and options with a number that is not in
its JCS form.

A task that runs alone has no identity.  Its manifest entries carry the
canonical task ID and no identity
([manifest.md F4](manifest.md#f4-entries)).

### I7: One render only

**Decision: dedupe happens within one render.  Nothing is cached across
renders.**

A cache keyed by the identity would let a render skip tasks that an earlier
render ran.  It is out of scope, and the identity does not prevent it later.
Within one render, the programs and the process environment are the same
for every task, so the identity leaves them out.  A cache across renders
would also have to hash:

- the `helm` binary, and the `kubectl` that runs `kubectl kustomize`, by
  version and build;
- the environment that those programs read, such as the `HELM_*` variables
  and the plugin directories;
- the holos version, because holos fixes flags such as `--include-crds` and
  `--kubeconfig /dev/null` and writes the values file with its own YAML
  encoder.

Values that hold the build context's temp directory never share a run,
because the directory differs for each component.  This is recorded, and
changes nothing now.

### I8: Relation to workflow tasks

**Decision: the identity and the input digest of a workflow task are
computed the same way.**

holos-run/distro plans a workflow runner: a CUE document defines the tasks,
and a plugin starts a Temporal workflow for each, whose workflow ID comes
from the task's path and a digest of its inputs, so that a rerun attaches to
a finished run instead of building again.  That digest is the identity of
this chapter: the JCS of kind, options and name and digest pairs, through
the same helper.

The two differ in the path, on purpose.  The holos identity leaves the path
out, so tasks in different components share one run.  A workflow ID keeps
it, because a Temporal workflow ID names the history of one task, and a
build with side effects must not attach to another task's run.  A workflow
ID is thus the task path joined with the identity.

## Worked example: two components share one render

The instances `components/valkey-cache` and `components/valkey-sessions`,
each keyed by its path
([D3](schema.md#d3-task-naming-and-namespacing)), both render the
`valkey` chart at 1.4.0, with release `valkey`, namespace `valkey` and the
same values: `maxmemory: "256mb"`.  The chart holds two files, each ending
in one newline.  `Chart.yaml`:

```yaml
apiVersion: v2
name: valkey
version: 1.4.0
```

`templates/configmap.yaml`:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Release.Name }}
data:
  maxmemory: {{ .Values.maxmemory | quote }}
```

Step 3 pulls the chart once.  When the two `helm` tasks dispatch, holos
hashes the chart directory.  The tree lines are:

```text
941ec21b668c6f3106354e0132972214d3fe50618b397b77322644d9cdd5df0d  Chart.yaml
73a435c708883fdbd4d4a393248de88010c6986fc20932f18c1e31a9ccfd8e33  templates/configmap.yaml
```

The tree digest can be computed again with standard tools, from the chart
root.  The null-separated form handles spaces in file names; GNU
`sha256sum` escapes a name that holds a `\` or a newline, so the recipe
holds only for names without them:

```bash
find . -type f -printf '%P\0' | LC_ALL=C sort -z | xargs -0 sha256sum | sha256sum
```

```text
d97273caedbbd25eb5d831f9e9e2473ca612ba62498977ac643ee51e1920b5b2  -
```

Both tasks give the same JCS document, with no whitespace and the keys
sorted:

```json
{"inputs":[{"digest":"d97273caedbbd25eb5d831f9e9e2473ca612ba62498977ac643ee51e1920b5b2","name":"chart"}],"kind":"Helm","options":{"chart":{"name":"valkey","release":"valkey"},"namespace":"valkey","values":{"maxmemory":"256mb"}}}
```

Its sha256, the identity of both tasks, is
`c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78`.
Whichever of `components/valkey-cache:helm` and
`components/valkey-sessions:helm` reaches the memo first runs
`helm template`.  At concurrency 1 that is `valkey-cache`, which sorts
first (R7); at a higher concurrency the two may dispatch together, and
either may win.  The other waits, then copies the output into its own store
key.  The two `deploy` sinks run alone, as all sinks do.  The
[manifest example](manifest.md#worked-example) shows the files that result.
Had `valkey-sessions` set `maxmemory: "512mb"`, the options would differ,
and the two tasks would run apart.
