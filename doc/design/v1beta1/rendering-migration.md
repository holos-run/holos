# Rendering Migration: v1alpha5 and v1alpha6 Components

This chapter specifies how platforms holding v1alpha5 and v1alpha6
components render under the v1beta1 platform-wide DAG of
[rendering.md](rendering.md), so migration proceeds
component-by-component with no flag day.

Per-component API version dispatch is unchanged: `(*Component).TypeMeta()`
reads each component's `typemeta.yaml` discriminator
(`internal/component/component.go`, cited in the
[README](README.md#normative-the-go-tooling-knows-only-platform--component)),
so components of different API versions coexist in one platform.  Each
v1alpha5/v1alpha6 component instance becomes exactly one opaque node in the
platform DAG — "render component `<key>`", named by its key in
`spec.components` ([D3](schema.md#d3-task-naming-and-namespacing)), since
one path can appear once per cluster — with no intra-component task
visibility, no cross-component edges, no vendor dedup, and no task dedup
([identity.md](identity.md)).  v1beta1 components join the graph natively;
opaque nodes schedule under the same executor and the same
[R7](rendering.md#r7-deterministic-ordering)/[R8](rendering.md#r8-failure-semantics)
rules, so migrating a component changes its graph granularity and nothing
else.

Opaque nodes compile and build in-process, not through the JSON compiler
protocol.  A legacy component compiles in a goroutine with its own
`cue.Context`, as a v1beta1 component does
([R9](rendering.md#r9-parallel-compile)), through a new loader under the
v1beta1 case of the platform switch; the v1alpha5 and v1alpha6 loaders and
their `cueMutex` locks are not changed.  Its node runs the
phase-ordered `Build` quoted in
[rendering.md](rendering.md#before-the-v1alpha6-render-pipeline) in the same
process.  The spike of R9 covers this path too: concurrent
`load.Instances`, and the state that v1alpha6 shares within a process, such
as `onceWithLock` and the helm environment.  If the spike fails, legacy
components compile through the existing v1alpha6 JSON compiler subprocess,
unchanged; the protobuf protocol of the fallback pool carries v1beta1
TaskSets only.  A v1alpha6 platform does not use the platform DAG, and keeps
its JSON compiler subprocesses unchanged; the JSON protocol and the
per-component `vendor/{version}` cache retire together with v1alpha6
support, not before.

An opaque node has no task ID and no task identity, so its entries in
`holos.manifest.json` record the component key only, one for each file it
wrote ([manifest.md F4](manifest.md#f4-entries)).  Pruning treats its
files as it treats any other component's
([manifest.md F7](manifest.md#f7-pruning-rules)).

Opacity applies to execution, not validation.  The parent compiles every
legacy component's BuildPlan before executing the graph, and a BuildPlan
declares its final artifact paths (`spec.artifacts[].artifact` in
`api/core/v1alpha6/types.go`; likewise v1alpha5).  The parent enters those
declared paths into the platform-global final-artifact-path collision
check of
[rendering.md step 2](rendering.md#step-2-collect-tasksets-and-merge-into-one-dag)
alongside v1beta1 `Artifact` sink paths, so a final path a v1beta1 sink
declares that a legacy component also declares, or that lies under or over
one a legacy component declares, fails the render before any task runs
rather than racing to overwrite during execution.

A declared legacy path is not exclusive against another legacy path.  A
v1alpha6 directory artifact writes the files of its store under the
directory without removing what is already there, so legacy components
share a directory: in holos-run/distro, `project` writes a kubectl-slice
directory artifact `projects/<claim>`, and `product-planboard` writes its
RequestAuthentication and AuthorizationPolicy files into the same
directory.  `holos render component` subprocesses render both into one
directory, and so does the engine: two or more legacy components may
declare the same or overlapping paths.  A real collision is caught per file
instead.  The engine gives each opaque node an artifact store whose `Save`
into the write-to directory, the only write a v1alpha5 or v1alpha6 build
makes there, lists the files the artifact writes, claims each one for the
component in a platform-wide record of the render, and holds them until every
task of the render succeeded
([rendering.md R8](rendering.md#r8-failure-semantics)).  Holos then writes
the files in place, as the store's own `Save` does, so the bytes and modes are
those of 0.106.0.  A claim fails the render, naming both components and a colliding file, when
another component already claimed the file in the render, claimed a file at a
path the artifact needs as a directory, or claimed a file under a path the
artifact writes as a file; the render then writes nothing.  A component writing one file twice, from two artifacts
of its own store, is not a collision.  The files claimed are the ones the component holds, the record
its `holos.manifest.json` entries come from
([manifest.md F4](manifest.md#f4-entries)).
