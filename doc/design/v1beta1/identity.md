# Identity: Task Identity and Dedupe

This chapter specifies the identity of a v1beta1 task, and how the
platform-wide DAG of [rendering.md](rendering.md) uses it to run tasks with
the same inputs once.  A task shares its run only when it sets
`dedupe: true`.  Two tasks with the same identity give the same output, so
one run serves both: a Helm chart that three components render with the
same values and `dedupe: true` runs `helm template` once.  One different
value gives a different identity, and thus two runs.  The decisions
([I1](#i1-identity-encoding)–[I10](#i10-the-chart-pull-is-a-task)) are cited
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
- `options` is the task's kind-specific config object (`resources`, `data`,
  `helm`, `file`, `kustomize` or `join`), after the rules of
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
| `Data` | none | | |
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
task's options leave out `chart.version`, `chart.repository` and `pull`.**

`pull` configures the chart pull task ([I10](#i10-the-chart-pull-is-a-task)),
not the render, so two `Helm` tasks that differ only in it share a run.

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

**Decision: a task shares its run only when it sets `dedupe: true`.  Holos
computes the identity of such a task when it dispatches the task, from the
actual input bytes, after the chart pull.  A memo keyed by the identity,
kept for the whole render, shares one run among the tasks that have it.**

`dedupe` defaults to false
([schema.md D6](schema.md#d6-booleans-default-to-false)): a task runs on its
own inputs unless it asks to share.  This reverses v0.107.0, which shared
every task with the same identity unless it set `allowDuplicates: true`.
The old field is removed with no alias, so a platform that still sets it
fails CUE validation.  A task with dedupe false logs
`task <id> runs alone: dedupe is false` at debug level.

The memo is a singleflight in the general sense, not
`golang.org/x/sync/singleflight`, which forgets a key as soon as its call
returns: a task dispatched after a run has finished must still find it.

```mermaid
flowchart TB
  ready[Task is ready] --> dedupe{dedupe true?}
  dedupe -->|no| run[Run the task]
  dedupe -->|yes| user{identity set? I9}
  user -->|yes| seen
  user -->|no| skip{Kind says run alone? I6}
  skip -->|Artifact| run
  skip -->|Command, or Kustomize not hermetic| fail[Fail the task]
  skip -->|no| hash[Hash kind, options and input digests]
  hash -->|chart or number rule, I3 and I4| run
  hash --> seen{Same identity running or done?}
  seen -->|yes| share[Wait, then copy the shared output]
  seen -->|no| run2[Run, and share the output]
```

1. A worker pops the task from the ready queue
   ([R7](rendering.md#r7-deterministic-ordering)).  If it does not set
   `dedupe: true`, or it is an `Artifact` sink, the worker runs it as
   before.  If it sets `identity`, that string, namespaced by kind, is its
   key ([I9](#i9-a-user-identity)), and step 2 is skipped.  A `Command`, or
   a Kustomization that fails the check of [I6](#i6-tasks-that-run-alone),
   with no `identity` fails.
2. Holos reads the input bytes and computes the identity.  The store inputs
   exist, because their producers are predecessors.  The chart is on disk,
   because the pull task of
   [step 3](rendering.md#step-3-deduplicate-helm-chart-vendoring) is a
   predecessor of every `Helm` task that pulls
   ([I10](#i10-the-chart-pull-is-a-task)); the pull stays the step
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

**Decision: tasks with `dedupe` false, the default, and `Artifact` sinks
never share a run.  `Command` tasks and `Kustomize` tasks that are not
provably hermetic share a run only under a user identity
([I9](#i9-a-user-identity)): with `dedupe: true` and no `identity` they
fail the render, naming the task.**

- **`dedupe` false** is the default
  ([schema.md D6](schema.md#d6-booleans-default-to-false)).  Charts that
  use `randAlphaNum` or `genCA` give different output on each run, and
  sharing would make the output of several components the same, so they
  leave it false.
- **`Command`** is not hermetic.  It runs any program, which can read any
  file and the network.  Holos cannot hash what it reads.  A `Command` with
  `dedupe: true` and no `identity` fails before any task runs, in the
  per-kind check that `holos render component` runs too.  A `Command`
  transformer such as distro's `kubectl-slice` task leaves `dedupe` false:
  it must run on its inputs.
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

  Anything else is not hermetic: a remote `resources:` or `components:`
  entry (an `https://` or git URL), a `../` path, `helmCharts`, the plugin
  fields `generators`, `transformers` and `validators`, `openapi`,
  `configurations`, and any field not in the list, including fields that
  later kustomize releases add.  The check reads the store, so a
  Kustomization that fails it with `dedupe: true` and no `identity` fails
  when it is dispatched.
- **`Artifact`** sinks write platform-global paths, which step 2 keeps
  unique, so there is nothing to share.

[I3](#i3-the-chart-digest) and [I4](#i4-options) add two more cases: a chart
with a file that is not regular, and options with a number that is not in
its JCS form.

A task that runs alone has no identity.  Its manifest entries carry the
canonical task ID and no identity
([manifest.md F4](manifest.md#f4-entries)).  A task with a user identity
that shares records that string.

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

### I9: A user identity

**Decision: every task has an `identity` string.  With `dedupe: true`, a
non-empty `identity` is the task's dedupe key in place of the computed
identity, namespaced by kind.  The manifest records the string.**

The user can build the string in any way, for example in CUE from a chart
name and a digest of the values.  It is an advanced control: two tasks of
one kind with the same string share one run, even if their inputs are
different, and holos reads none of their inputs to check.  The memo key is
the kind and the string, so a `Command` and a `Helm` task with the same
string never share, and no user string can equal a computed identity.

- A `Command`, or a `Kustomize` task that is not hermetic
  ([I6](#i6-tasks-that-run-alone)), can share a run only with an
  `identity`, since holos cannot compute one.
- An `Artifact` sink runs alone with or without one.
- An `identity` without `dedupe: true` is valid and has no effect, and
  holos does not warn about it.  Later features over the graph, such as a
  move to KRO, can use it to name a task.
- The manifest entries of the task's files record the string as written,
  not the namespaced key ([manifest.md F4](manifest.md#f4-entries)).

### I10: The chart pull is a task

**Decision: the pull and unpack of a chart is a task of the platform graph,
`holos.internal:pull-<chart>-<digest>`, with the same `dedupe` and
`identity` fields as every other task.  Holos makes it from a `Helm` task,
and it is not in the TaskSet.  The user sets it from CUE in
`helm.pull: {dedupe: bool, identity: string}`.**

Most of the value of dedupe is in the chart pull: many components read the
same chart, and holos should unpack it once.  The pull task runs only for a
`Helm` task whose chart is not committed in its component's
`vendor/<version>/<chart>` directory
([rendering.md step 3](rendering.md#step-3-deduplicate-helm-chart-vendoring)).

- **`pull.dedupe: true`** shares one pull task among the `Helm` tasks of the
  platform with the same chart key `(repository.url, chart.name,
  chart.version)`, as [R6](rendering.md#r6-shared-vendor-task-identity)
  names it.  The task pulls into the user's chart cache, under the sha256
  of the key, unless the chart is there, then copies the chart into each
  consumer's vendor directory.  The `Helm` tasks that share a key must
  declare the same repository auth.
- **`pull.dedupe: true` with `pull.identity`** shares one pull task among
  the `Helm` tasks with the same string, even for two charts.  The task
  with the least canonical ID owns the pull: its chart and its repository
  auth are used for every task that shares it.  The pull goes through the
  chart cache of the owner's chart key, and copies the chart into the vendor
  directory of each task with the owner's chart key.  A task with another
  chart key reads the owner's chart from the cache for this render, and
  holos writes nothing to its vendor directory: that directory is where a
  committed chart of the task's own key lives, and holos would read the
  owner's chart there on every later render, with or without the identity.
  The node name digests the string, with a prefix of its own, so it never
  equals the node of a chart key.
- **`pull.dedupe: false`** gives the `Helm` task a pull task of its own,
  named by a digest of the `Helm` task's canonical ID.  It pulls and
  unpacks its own copy in a new directory under `holos/charts-tmp`, beside
  the chart cache and not from the cached chart, copies it into the vendor
  directory, and removes the new directory.  It logs
  `task <id> runs alone: dedupe is false` at debug level.

Every pull task copies a chart into a vendor directory through a new
directory of its own beside it, `<chart>.holos-new-<random>`, which it
renames into place once the copy is whole.  Instances of one component path
share one vendor directory, so several pull tasks may copy to it at once:
the first rename wins, and the others remove their copy.

The core `Helm` type defaults `pull.dedupe` to false, as every bool
([schema.md D6](schema.md#d6-booleans-default-to-false)).  The author
`#Helm` wrapper sets it to true, and the docs recommend true.  The
`helm template` render stays a separate task with its own `dedupe`, which
defaults to false: the render writes only its output, not the chart
directory, so it has no unpack to share.  `pull` is not part of the
render's identity ([I4](#i4-options)).  A pull task writes no artifact, so
it has no manifest entry.

## Worked example: two components share one render

The instances `components/valkey-cache` and `components/valkey-sessions`,
each keyed by its path
([D3](schema.md#d3-task-naming-and-namespacing)), both render the
`valkey` chart at 1.4.0, with release `valkey`, namespace `valkey` and the
same values: `maxmemory: "256mb"`.  Both `helm` tasks set `dedupe: true`.  The chart holds two files, each ending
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
