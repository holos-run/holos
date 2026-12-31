# Rendering: Parallel Compile and the Platform-Wide DAG

This chapter specifies how v1beta1 renders a platform: goroutines, each with
its own `cue.Context`, evaluate every component's CUE concurrently and
return each component's TaskSet; the process merges all TaskSets into one
platform-wide DAG, deduplicates helm chart vendoring across components,
topologically sorts the graph, and executes it with bounded concurrency,
running tasks with the same identity once ([identity.md](identity.md)).  A
pool of compiler subprocesses speaking a protobuf stdin/stdout protocol is
the fallback design, kept in full below, if the goroutine compile fails its
spike ([R9](#r9-parallel-compile)).  It is the design authority for
Phase 2 — HOL-1494 (parallel compile) and HOL-1495 (platform DAG)
transcribe the pipeline below; its decisions
([R1](#r1-wire-framing)–[R9](#r9-parallel-compile)) are cited as
`rendering.md#r1-wire-framing` and so on — and builds on
[schema.md](schema.md) decisions [D1](schema.md#d1-edge-derivation)
(derived edges) and [D3](schema.md#d3-task-naming-and-namespacing)
(canonical task IDs).

## Before: the v1alpha6 render pipeline

### The JSON compiler protocol

`holos render platform` already avoids evaluating CUE for every component in
its own process: it spawns compiler subprocesses and speaks newline-delimited
JSON to them over stdin and stdout.  The request and response types, from
[`internal/compile/compile.go`](../../../internal/compile/compile.go)
(lines 31–45):

```go
type BuildPlanRequest struct {
	APIVersion string `json:"apiVersion,omitempty" yaml:"apiVersion,omitempty"`
	Kind       string `json:"kind,omitempty" yaml:"kind,omitempty"`
	Root       string `json:"root,omitempty" yaml:"root,omitempty"`
	Leaf       string `json:"leaf,omitempty" yaml:"leaf,omitempty"`
	WriteTo    string `json:"writeTo,omitempty" yaml:"writeTo,omitempty"`
	TempDir    string `json:"tempDir,omitempty" yaml:"tempDir,omitempty"`
	Tags       []string
}

type BuildPlanResponse struct {
	APIVersion string          `json:"apiVersion,omitempty" yaml:"apiVersion,omitempty"`
	Kind       string          `json:"kind,omitempty" yaml:"kind,omitempty"`
	RawMessage json.RawMessage `json:"rawMessage,omitempty" yaml:"rawMessage,omitempty"`
}
```

The pool mechanics live in `compile.go` lines 149–254.  `Compile()` runs a
producer/consumer over a `tasks` channel: one producer feeds a
`BuildPlanRequest` per component, and each of N consumers owns one
long-lived subprocess started as `exec.CommandContext(ctx, exe, "compile")`
— the same holos executable re-invoked as its own compiler — with a
`json.Encoder` on its stdin and a `json.Decoder` on its stdout, reused
request after request until the channel closes.  Stderr is buffered per
subprocess and surfaced when a decode fails or the process exits uncleanly.

v1beta1 replaces this process topology with goroutines
([R9](#r9-parallel-compile)).  If the spike of R9 fails, v1beta1 keeps the
topology — long-lived pooled subprocesses, one in-flight request each — and
replaces the wire format, as [R1](#r1-wire-framing)–[R5](#r5-proto-toolchain)
specify.  A v1alpha6 platform keeps the JSON protocol unchanged.

### Why compilers are subprocesses

From [`internal/cue/cue.go`](../../../internal/cue/cue.go) (lines 26–27):

```go
// cue context and loading is not safe for concurrent use.
var cueMutex sync.Mutex
```

Every CUE evaluation in a holos process — `BuildInstance` and everything
above it — serializes on this one mutex: goroutines cannot make CUE
evaluation parallel; only additional processes can, each with its own CUE
runtime.  This is the entire reason the compiler pool exists.  A softer
second reason: CUE evaluation is memory-hungry
(`internal/platform/platform.go` lines 174–175 limits goroutines "due to
CUE memory usage concerns"), and a subprocess returns its memory to the
operating system when it exits.

The first reason no longer holds.  Holos `main` is on CUE v0.18.  The
v0.17.0 release notes say that "using cue.Values concurrently is now fully
supported", and v0.18.0 says that "Values are immutable and all methods can
be invoked concurrently".  No release documents that concurrent
`load.Instances` calls are safe, and v0.17.1 fixed two hangs that v0.17.0
introduced, so [R9](#r9-parallel-compile) proves it with a spike before the
engine is built.  The second reason, memory, is what the spike measures.

### The phase-ordered Build

After compilation, v1alpha6 executes each component's BuildPlan with a
per-component worker pool.  From
[`internal/component/v1alpha6/v1alpha6.go`](../../../internal/component/v1alpha6/v1alpha6.go)
(lines 668–711), `Build` starts `Opts.Concurrency` workers over a `tasks`
channel and one producer per artifact; `buildArtifact` (lines 590–660) then
hard-codes the pipeline shape: all generators run concurrently, then a
`wg.Wait()` barrier, then transformers run sequentially as a single task,
then another barrier, then validators run concurrently, then a final barrier
before the artifact file is written:

```go
	// Process Generators concurrently
	for gid, gen := range artifact.Generators {
		// ... one generatorTask per generator sent to the pool
	}
	wg.Wait()

	// Process Transformers sequentially
	// ... one transformersTask wrapping the whole list
	wg.Wait()

	// Process Validators concurrently
	for vid, val := range artifact.Validators {
		// ... one validatorTask per validator sent to the pool
	}
	wg.Wait()

	// Write the final artifact
	out := string(artifact.Artifact)
	if err := opts.Store.Save(opts.AbsWriteTo(), out); err != nil {
```

The DAG is implicit in the barriers, fixed per artifact, and invisible
across components: nothing can order a task in one component after a task
in another.  v1beta1 replaces this model with the explicit graph of
[D1](schema.md#d1-edge-derivation), scheduling one graph for the whole
platform rather than one phase sequence per artifact.

### The per-component chart cache

Helm charts are vendored per component today.  From `v1alpha6.go` (lines
151–155):

```go
func (t *generatorTask) helm(ctx context.Context) error {
	h := t.generator.Helm
	// Cache the chart by version to pull new versions. (#273)
	cacheDir := filepath.Join(t.opts.AbsLeaf(), "vendor", t.generator.Helm.Chart.Version)
	cachePath := filepath.Join(cacheDir, filepath.Base(h.Chart.Name))
```

When the cache path does not exist, the pull runs under `onceWithLock`
(line 172), a mkdir-based filesystem lock preventing concurrent pulls into
the *same* `vendor/{version}` directory.  The dedup scope is the directory,
not the chart: two components sharing a chart at the same version hold two
cache paths and pull twice.  Step 3 centralizes this mechanism into one
shared vendor task per distinct chart.

## Parallel compile

### R9: Parallel compile

**Decision: compile components in goroutines, each with its own
`cue.Context`, on CUE v0.18.  A spike proves it first; if the spike fails,
the protobuf compiler pool of [R1](#r1-wire-framing)–[R5](#r5-proto-toolchain)
goes in as designed.**

The parent starts N goroutines, where N is `--concurrency`, and feeds one
selected component to each at a time through the producer/consumer shape
of `Compile()` in `compile.go`.  Each goroutine creates its own
`cue.Context`, loads and evaluates the component's instance, and returns
the TaskSet as a value, with no wire protocol, no protobuf and no `buf`.

This path is new code under the v1beta1 case of the platform switch, and
takes no global lock.  Today every CUE load serializes on a package-level
`cueMutex`: `BuildInstance` in `internal/cue/cue.go` (line 26) and the
component loader `BuildInstance` in `internal/component/cue.go` (line 20).
Neither is removed or changed; the v1alpha5 and v1alpha6 paths keep them.
Under a v1beta1 platform, v1alpha5 and v1alpha6 components are opaque nodes
and load through a new loader under the v1beta1 case, with their own
`cue.Context`, then build in the same process
([rendering-migration.md](rendering-migration.md)).  A compile error is
returned with the component key and CUE's error text, as
[R4](#r4-error-propagation) specifies for the pool, and
[R8](#r8-failure-semantics) applies.

The spike runs before the engine is built, on the holos-run/distro
platform, and covers concurrent `load.Instances` and the shared state of
v1alpha6 (`onceWithLock`, the helm environment).  It passes when:

1. `go test -race` finds nothing;
2. the distro render is no slower than today; and
3. peak RSS is at most 2 times the sum of today's largest single compiler
   subprocess at the same concurrency.

Goroutines share one heap, where a subprocess gives its memory back to the
operating system when it exits; the third rule bounds that cost.  If any
rule fails, the compiler pool of the next section goes in, with its wire
format as R1–R5 specify.  The protobuf protocol carries v1beta1 TaskSets
only; in that fallback, v1alpha5 and v1alpha6 components compile through
the existing v1alpha6 JSON compiler subprocess, unchanged.

## The fallback compiler protocol: protobuf over stdin and stdout

This section applies only if the spike of [R9](#r9-parallel-compile) fails.
One request per component compile, sent by `holos render platform` to a
pooled compiler subprocess over stdin; one response per request on stdout.
The messages below are normative; Phase 2 (HOL-1494) transcribes them into
`proto/holos/compiler/v1beta1/compiler.proto` (no `.proto` files exist in
the repository today — [R5](#r5-proto-toolchain) picks the toolchain).

```proto
syntax = "proto3";

package holos.compiler.v1beta1;

// CompilerHello is the first message a compiler subprocess writes to
// stdout, before reading any request.  The parent verifies it before
// sending the first CompileRequest (R3).
message CompilerHello {
  // version of the holos executable acting as the compiler.
  string version = 1;
  // api_versions lists the TaskSet api versions the compiler can emit,
  // e.g. "v1beta1".
  repeated string api_versions = 2;
}

// CompileRequest represents one component compile.
message CompileRequest {
  // root is the platform root (CUE module root).
  string root = 1;
  // leaf is the component path relative to root.
  string leaf = 2;
  // write_to is the output directory for final artifacts.
  string write_to = 3;
  // temp_dir is the build temp directory injected into BuildContext.
  string temp_dir = 4;
  // tags are CUE @tag() injections: component name, labels, annotations.
  repeated string tags = 5;
  // config is a JSON-encoded #Config value unified into the component
  // (the Phase 5 injection point).  Empty until Phase 5.
  bytes config = 6;
}

// Error represents a failed component compile (R4).
message Error {
  // leaf is the component path relative to root, attributing the failure.
  string leaf = 1;
  // message is the human-readable error, carrying CUE's error text with
  // file positions verbatim.
  string message = 2;
}

// CompileResponse represents the result of one CompileRequest.
message CompileResponse {
  oneof result {
    // task_set is the component's JSON-encoded TaskSet (R2).
    bytes task_set = 1;
    // error reports a compile failure; the subprocess stays alive (R4).
    Error error = 2;
  }
}
```

### R1: Wire framing

**Decision: messages are binary protobuf, delimited by a varint length
prefix (the standard `protodelim` framing), in both directions.**

Newline-delimited JSON is retired for three reasons.  First, message
boundaries: a length prefix states exactly how many bytes to read, so a
subprocess killed mid-message yields a clean truncation error rather than a
JSON syntax error at an arbitrary token, and binary payloads (`bytes`
fields) need no base64 detour.  Second, schema discipline: the current wire
format is whatever `encoding/json` does to the Go structs — the
`Tags []string` field (`compile.go` line 38) carries no json tag, so the
wire spells it `Tags` while every other field is camelCase, an accidental
protocol commitment nobody decided; protobuf makes the wire schema an
explicit, reviewed artifact with defined unknown-field semantics.  Third,
evolution: `buf breaking` can gate changes to a `.proto` file in CI; no
equivalent guard exists for ad-hoc JSON structs.  Go implementations use
`google.golang.org/protobuf/encoding/protodelim`, which implements exactly
this framing.

### R2: TaskSet payload encoding

**Decision: the TaskSet crosses the wire as JSON in a `bytes` field, not as
a fully modeled protobuf message.**

The TaskSet is born as a CUE export, which is JSON; its normative schema
is `api/core/v1beta1/types.go` plus the published CUE schema
([schema.md](schema.md)).  Modeling it as protobuf messages would create a
third normative schema for the same shape, and the three would drift — the
duplication disease v1beta1 eliminates by collapsing the v1alpha6 wrapper
kinds.  With `bytes` + JSON the parent decodes and validates the TaskSet
with the same code path Phase 1 uses, and the compiler's CUE-to-wire step
is a straight export with no re-marshaling.  Revisit only if a later phase
needs partial decode or streaming; the `oneof` admits a message-modeled
variant as a new field without breaking old readers.

### R3: Versioning and negotiation

**Decision: the proto package name (`holos.compiler.v1beta1`) versions the
message schema; a `CompilerHello` handshake verifies the same-binary
invariant at startup; the parent selects the protocol by spawning
`holos compile --protobuf`.**

The parent spawns its own executable (`util.Executable()`), so both ends of
the pipe are the same build and skew is structurally impossible in normal
operation.  The handshake makes that invariant *checked* rather than
assumed: the subprocess writes `CompilerHello` before reading anything; the
parent verifies `version` matches its own and `api_versions` contains the
version it needs, failing fast with a clear error instead of a framing
error deep into the stream — which matters the moment anything relaxes the
invariant, such as a cross-version testing override or a packaging mistake
that puts a stale `holos` on `PATH`.  Bare `holos compile` keeps speaking
the v1alpha6 JSON protocol unchanged for as long as v1alpha6 components
are supported (see [Migration](#migration)); the `--protobuf` flag selects
the new protocol, and a future `holos.compiler.v1beta2` package would
arrive as a new flag value or a `CompilerHello` capability, negotiated
before the first request.

### R4: Error propagation

**Decision: compile failures are structured `Error` responses carrying the
component path and the CUE error text, which the parent attributes to the
component key; the subprocess survives them.
Protocol failures are fatal: the subprocess exits nonzero and the parent
surfaces its buffered stderr.**

A component that fails to evaluate is a normal, expected outcome — one bad
component must not tear down a pooled subprocess that other components'
requests are queued behind.  The compiler catches the evaluation error,
responds with `Error{leaf, message}` (preserving CUE's formatted positions,
as `BuildPlan.Load` does today by returning `v.Err()` unwrapped), and reads
the next request.  Two instances can share a `leaf`
([D3](schema.md#d3-task-naming-and-namespacing)), so the parent attributes
the failure to the component key of the request it sent, since each
subprocess has one request in flight, and applies
[R8](#r8-failure-semantics).  Framing corruption, an unparseable message,
or an unsupported request are protocol errors: the subprocess writes detail
to stderr and exits nonzero, and the parent reports the buffered stderr
exactly as `compiler()` does today (`compile.go` lines 213–228).

### R5: Proto toolchain

**Decision: `buf` manages the proto module; generated Go code is committed
to the repository.**

The `.proto` files live under `proto/` with `proto/holos/compiler/v1beta1/compiler.proto`
as the first file; `buf generate` writes Go code to
`internal/gen/holos/compiler/v1beta1/` — under `internal/` because the
compiler protocol is a private interface between a holos parent and its own
subprocess, not a public API.  Generated code is committed so `go build`
needs neither network access nor a locally installed `protoc`/`buf`; CI
runs `buf lint` and `buf breaking` against the base branch and verifies
committed code matches `buf generate` output, as the repository already
does for other generated artifacts.

## The platform-wide DAG

Six steps take a Platform to a fully rendered deploy tree.  Steps 1–3 build
the graph; steps 4–5 execute it; step 6 hands the result to the next phase.

### Step 1: load the platform and fan out

The parent loads the platform exactly as today:
`internal/platform/platform.go` `Load` (lines 129–157) reads the type meta,
switches on `APIVersion`, builds the CUE instance, and decodes the `holos`
field value; v1beta1 adds one case to the dispatch.  Component selection
(`Select` with label selectors) is unchanged.  The parent then compiles
every selected component in N goroutines, where N is `--concurrency`, each
with its own `cue.Context` ([R9](#r9-parallel-compile)).  If the spike of
R9 fails, the parent instead spawns N compiler subprocesses and feeds one
`CompileRequest` per selected v1beta1 component through the
producer/consumer topology carried over from `Compile()` in `compile.go`;
v1alpha5 and v1alpha6 components go to the existing JSON compiler
subprocesses, unchanged.

### Step 2: collect TaskSets and merge into one DAG

Each compile yields one component's TaskSet.  The parent
validates it (the same schema validation Phase 1 applies), derives
intra-component edges per [D1](schema.md#d1-edge-derivation), and
namespaces every task into its canonical ID `<component>:<task-name>`
per [D3](schema.md#d3-task-naming-and-namespacing), where `<component>` is
the instance's key in `spec.components`, not its path, which a platform can
list more than once; the merge is then a
struct union keyed by canonical ID with no positional conflict.
Artifact-store paths are namespaced exactly as task names are: the merge
rewrites every task's `inputs` and `output` store paths to canonical store
keys `<component>:<store-path>`, so `vault.gen.yaml` in two
components names two distinct store entries, even when both are instances
of one component path, and derived data-flow edges never cross a component
boundary.  A key may hold colons (D3), so the store keys its entries by the
pair of component key and store path, and writes `<component>:<store-path>`
only in messages.  Task dedupe does not change this: tasks with the same
identity share one run, not one node or one store key, and the shared
output is copied into each component's store key
([identity.md I5](identity.md#i5-computed-at-dispatch-shared-by-a-singleflight)).
D1's write-once rule applies to the
canonical store keys, extending Phase 1's per-TaskSet check platform-wide
with no possibility of accidental cross-component collision.
Cross-component edges arrive two ways: explicit `dependsOn` keys
containing a colon (canonical IDs, per D3), and the synthetic vendor edges
of step 3.  Final artifact paths (`Artifact` task `path` values, relative
to the write-to directory) are deliberately *not* namespaced — they are
platform-global, and two sinks declaring the same path is an error naming
both canonical IDs.

### Step 3: deduplicate helm chart vendoring

**Decision (R6 below): components sharing a chart share one vendor task.**
After the merge, the parent scans every `Helm` task and computes its dedup
key: the triple **`(repository.url, chart.name, chart.version)`**.  For
each distinct key it synthesizes ONE vendor task node that pulls the chart
into a shared chart cache, copies it into the `vendor/{version}` directory
of each component that reads it, and adds an edge from that node to every
`Helm` task carrying the key.  Where v1alpha6 pulls into a per-component
directory guarded by a per-path filesystem lock (`vendor/{version}` +
`onceWithLock`, quoted [above](#the-per-component-chart-cache)), v1beta1
lifts the same once-only semantics into the graph: the dedup is a node, the
ordering is an edge, and the scheduler provides the mutual exclusion for
free.  The key deliberately excludes repository credentials — chart
identity is content, not access: `Helm` tasks sharing a key MUST declare
identical `repository.auth` configurations or the graph build fails naming
the conflicting canonical IDs, and the vendor task pulls with the agreed
configuration, so credential selection never depends on scan order.  A
component whose chart is committed inside its module (the hermetic-vendoring
convention of the
[README](README.md#normative-the-transparency-principle)) needs no pull:
its `Helm` task gets no vendor edge and reads the committed chart.

The vendor node is the pull task of
[identity.md I10](identity.md#i10-the-chart-pull-is-a-task), which the
`Helm` task's `helm.pull` controls.  The key above holds for
`pull.dedupe: true`, which the author `#Helm` wrapper sets.  With
`pull.identity` the Helm tasks with the same string share one pull task,
with the chart and auth of the least canonical ID, and
with `pull.dedupe: false`, the default of the core `Helm` type, each `Helm`
task gets a pull task of its own.

The shared pull is the step before the hash.  It dedupes the download only;
the `helm template` render, and every other deterministic task, is shared
by task identity at dispatch, which hashes the pulled or committed chart
directory ([identity.md](identity.md),
[I3](identity.md#i3-the-chart-digest) and
[I5](identity.md#i5-computed-at-dispatch-shared-by-a-singleflight)).

### R6: Shared vendor task identity

**Decision: synthetic vendor tasks live under the reserved virtual
component key `holos.internal`; the task name is `pull-` + the sanitized
chart name + `-` + the first 12 hex digits of the SHA-256 of the dedup
key.**

Canonical IDs parse as `<component>:<task-name>` (D3), so synthetic
nodes need a component key no real component can claim: holos validates
at platform load that no component key equals `holos.internal`, and that
no component path equals or nests under it, so IDs like
`holos.internal:pull-valkey-3f9ac81b2e44` cannot collide.  The task name
must satisfy D3's RFC 1123 label constraint, so the chart name is
sanitized (characters outside `[a-z0-9-]` map to `-`, uppercase folds)
and the digest — computed over the key triple joined with `\n` —
disambiguates distinct keys that sanitize alike.  A
truncated digest cannot guarantee uniqueness, so the parent — which holds
the complete set of dedup keys when it synthesizes the nodes — MUST verify
the key-to-ID mapping is injective and fail the render naming both key
triples on a collision — astronomically unlikely, but a silent collision
would merge two unrelated chart pulls, so it is checked, not assumed.  The
full (untruncated) digest keys the cache directory, which lives under the
user cache directory, outside the platform repository, so repeated renders
reuse pulled charts and a render leaves no untracked cache files in the
platform.  After the pull, the vendor task copies the chart into each
consuming component's `vendor/{version}/{chart}` directory that lacks it,
the layout `holos render component` writes, and the `Helm` task reads it
there, so a render still vendors new charts for a site to commit.  The graph node serializes pulls
within one render only; shared-cache writes stay guarded by the
mkdir-based `onceWithLock` mechanism quoted
[above](#the-per-component-chart-cache), retained at the cache-directory
level, so concurrent `holos render` processes never collide on a cache
path.

The vendor task's ID names a graph node; it is not a task identity.  The
dedup key above selects which pulls to merge before any chart is on disk.
The identity of a `Helm` task is computed later, from the chart content
the pull produced, and leaves out `chart.version` and `chart.repository`,
the credentials included
([identity.md I3](identity.md#i3-the-chart-digest)).

### Step 4: topological sort and bounded execution

The parent executes the merged DAG with Kahn's algorithm over a
deterministically ordered ready queue, dispatching to a bounded pool of
errgroup workers (the worker-pool shape of v1alpha6's `Build`, promoted
from one component's artifacts to the whole platform):

1. Compute every task's in-degree; insert all in-degree-zero tasks into
   the ready queue.
2. Each of N workers pops the minimum ready task, runs it, then decrements
   its successors' in-degrees, inserting any that reach zero.
3. The render completes when all tasks have run; cycles are reported at
   graph-build time (D1), before any task runs.

When a worker pops a task, it computes the task's identity and joins a run
with the same identity if there is one
([identity.md I5](identity.md#i5-computed-at-dispatch-shared-by-a-singleflight)).
The graph and the order of R7 are the same either way.

### R7: Deterministic ordering

**Decision: the ready queue is a min-heap ordered by canonical task ID,
byte-wise lexicographic.  Dispatch order is a deterministic function of the
completion order.**

Whenever the executor chooses among ready tasks, the choice is the smallest
canonical ID — reproducible across runs, platforms, and Go versions, with
no reliance on map iteration order.  Task *outputs* are schedule-independent
anyway (tasks are functions of their declared inputs, and outputs are
write-once), so determinism here buys reproducible logs, reproducible
failure attribution, and diffable execution traces rather than correctness.
Byte-wise lexicographic order is deliberately naive — not makespan-optimal,
as the [worked example](#worked-example-three-components-two-sharing-a-chart)
shows — but optimality would require duration estimates the executor does
not have, and determinism is worth more than a heuristic's occasional step.

### Step 5: failure semantics

What happens when a task fails is a single recorded decision, plus the
write discipline that makes the decision safe.

### R8: Failure semantics

**Decision: fail fast.  The first task failure cancels the shared context;
no new tasks dispatch, running tasks are cancelled, and the render exits
nonzero naming the failed task's canonical ID.**

Compile errors ([R4](#r4-error-propagation)) and task failures get the
same treatment: the errgroup's context cancellation stops the world,
exactly as `Compile()` and `Build` already fail today.

**A render that fails writes no artifact.**  An `Artifact` sink holds its
artifact in memory: the final path, whether it is a directory, and the files
with their bytes.  Holos writes the held bytes only after every task of every
selected component succeeded, and after no policy refused a file
([resources.md V3](resources.md#v3-the-policy-of-a-taskset)).  This holds for each site with a v1beta1
platform, its v1alpha5 and v1alpha6 components included, and for a v1beta1
component in `holos render component`.  Three things follow:

- **A task that depends on an `Artifact` task runs before the file is on
  disk.**  It has to read the artifact's input, not the write-to directory.
- **The rule is about the write-to directory.**  Two things still happen
  before the last task succeeded: the first pull of a Helm chart fills the
  component's `vendor/` directory, and the recovery below cleans up what a
  broken render left behind.
- **A write that fails, such as on a full disk, stops the render half way.**
  Some artifacts are then new and some are old.  No v1beta1 artifact is
  partly written.

`holos render component` of a v1alpha5 or v1alpha6 component by itself
writes as it did before v1beta1.

The write algorithm is normative.  Holos materializes the artifact at a
temporary path under the write-to directory (same filesystem, so rename
cannot degrade to a copy), then promotes it with `rename(2)`; for a file
artifact the rename atomically replaces any existing file.  POSIX offers
no atomic directory swap, so a directory artifact uses a recoverable
two-rename sequence with well-known suffixes: materialize the complete
tree at `<dest>.holos-new`, rename any existing destination to
`<dest>.holos-old`, rename `<dest>.holos-new` into place, then delete
`<dest>.holos-old`.  A reader never observes a mixed old-and-new tree, and
at least one complete copy exists at every instant.  A crash can leave the
destination absent only between the two renames, and recovery is defined
so the last complete render is never destroyed: a render that finds
`<dest>` missing with `<dest>.holos-old` present MUST restore the old tree
by renaming it back before executing; leftover `.holos-new` paths are
always deleted, and a `.holos-old` path is deleted only while `<dest>`
exists.  The files of a v1alpha5 or v1alpha6 component are written in place
instead, since such components share directories
([rendering-migration.md](rendering-migration.md)).  Pruning and the manifest
come last: only after every artifact is written does holos prune, then write `holos.manifest.json`, then its
sidecar, so a failed render leaves the previous manifest
([manifest.md F8](manifest.md#f8-the-order-of-writes)).
Continue-on-error scheduling of independent subgraphs is
deliberately out of scope: a partially rendered deploy tree that *looks*
complete is a deployment hazard, and CI use cases wanting maximal error
reporting can re-render per component.  Any future `--keep-going` arrives
as an explicit opt-in; fail-fast stays the default.

### Step 6: the result

When the graph completes, every component's resources are rendered, and holos
writes them under the write-to directory.  The parent assembles the complete
listing of rendered resources organized by **Profile, Role, and Component**:
the component labels injected at compile time (`ComponentLabelsTag`, carried
on each TaskSet's `metadata.labels` per
[schema.md](schema.md#buildcontext-and-cue-tags-carry-over)) carry the
profile and role names the author layers assigned, so the grouping is a
fold over TaskSet metadata — the Go tooling still knows nothing of profiles
and roles structurally, honoring the
[layer-model normative rule](README.md#normative-the-go-tooling-knows-only-platform--component).
Before it writes, holos unifies each held file with the policy of its component
([resources.md V3](resources.md#v3-the-policy-of-a-taskset)).  The files written are listed
in `holos.manifest.json` ([manifest.md](manifest.md)), with the identity of
the task that produced each.  Tasks with the same identity already share
one run within a render ([identity.md](identity.md)); a cache across
renders keyed by the same identity is a deferred design, and
[identity.md I7](identity.md#i7-one-render-only) records what it would also
have to hash.

## Worked example: three components, two sharing a chart

Three components, each keyed by its path (D3) and each with the two-task
pipeline of the
[schema.md worked example](schema.md#worked-example-two-tasksets-unify-into-one-struct)
(`helm` → `deploy`):

| Component | Chart | Repository | Version |
| -- | -- | -- | -- |
| `components/valkey-cache` | `valkey` | `https://charts.example.com` | `1.4.0` |
| `components/valkey-sessions` | `valkey` | `https://charts.example.com` | `1.4.0` |
| `components/argocd` | `argo-cd` | `https://argoproj.github.io/argo-helm` | `7.7.0` |

Two distinct dedup keys emerge: the valkey triple, shared by two
components, and the argo-cd triple.  Step 3 synthesizes one vendor node per
key (digests abbreviated), and the merged platform DAG is:

```mermaid
graph TD
  PV["holos.internal:pull-valkey-3f9ac81b2e44"]
  PA["holos.internal:pull-argo-cd-9d1e5a7c0b2f"]
  VCH["components/valkey-cache:helm"]
  VCD["components/valkey-cache:deploy"]
  VSH["components/valkey-sessions:helm"]
  VSD["components/valkey-sessions:deploy"]
  AH["components/argocd:helm"]
  AD["components/argocd:deploy"]
  PV --> VCH
  PV --> VSH
  PA --> AH
  VCH --> VCD
  VSH --> VSD
  AH --> AD
```

The valkey chart is pulled once, not twice — the two `helm` tasks share the
`pull-valkey` node — and each `deploy` sink follows its `helm` task through
a derived data-flow edge (D1).  When the two valkey `helm` tasks have the
same values, they have the same identity, and `helm template` runs once
too: the second task waits for the first and copies its output
([identity.md](identity.md#worked-example-two-components-share-one-render)).
The table below shows the schedule with distinct values, where each task
runs.

Executing at concurrency 2, with unit task durations for illustration.  The
initial ready set is the two vendor nodes (in-degree zero); every choice
among ready tasks takes the lexicographically smallest canonical ID (R7):

| Step | Worker 1 | Worker 2 |
| -- | -- | -- |
| 1 | `holos.internal:pull-argo-cd-9d1e5a7c0b2f` | `holos.internal:pull-valkey-3f9ac81b2e44` |
| 2 | `components/argocd:helm` | `components/valkey-cache:helm` |
| 3 | `components/argocd:deploy` | `components/valkey-cache:deploy` |
| 4 | `components/valkey-sessions:helm` | *(idle)* |
| 5 | `components/valkey-sessions:deploy` | *(idle)* |

After step 1 all three `helm` tasks are ready; `components/argocd:helm` and
`components/valkey-cache:helm` win the tie-break.  After step 2 the ready
queue holds the two completed pipelines' `deploy` sinks and the
still-waiting `components/valkey-sessions:helm`, which sorts last and waits
again.  The schedule finishes in 5 steps where a duration-aware scheduler
could finish in 4 (run `valkey-sessions:helm` at step 2) — R7's trade,
determinism over heuristic optimality, made visible.

## Implementation notes

The engine is `internal/platform/v1beta1/engine`, on the scheduler of
`internal/dag`.  It follows steps 1–5 with these choices, which the design
left open or which the implementation forced:

- **Store keys.**  Each component keeps its own artifact store, so a store
  key is the pair of component key and store path without rewriting the
  paths a task declares.  Data-flow edges are derived within each
  component, as step 2 requires.
- **Opaque nodes.**  The node of a v1alpha5 or v1alpha6 component has the
  component key as its graph ID, and messages name it "render component
  `<key>`", since it has no task ID (rendering-migration.md).  A key may hold
  a colon, so the engine rejects an opaque node ID equal to another
  component's canonical task ID, naming both components, and rejects a
  `dependsOn` key that names an opaque node.  Two opaque nodes may declare
  the same or overlapping artifact paths, a directory they share; the
  engine records each file an opaque node writes and fails the render when
  two components write one file (rendering-migration.md).
- **Chart cache and vendoring.**  The cache of R6 is outside the platform
  repository, at `holos/charts/<sha256 of the dedup key>/` under the user
  cache directory (`os.UserCacheDir`, which honors `XDG_CACHE_HOME`), so a
  render leaves no untracked cache files in the platform.  Every Helm task
  reads its chart from its component's `vendor/<version>/<chart>`, the
  layout `holos render component` writes.  A chart already there is
  committed: no pull and no vendor edge.  Otherwise the shared vendor task
  pulls the chart into the cache once, then copies it into the vendor
  directory of each component that reads it, so `holos render platform`
  still vendors a new chart for the site to commit.
- **Sinks.**  A file sink, like a directory sink, is materialized at
  `<dest>.holos-new`, so the recovery rule of R8 also removes a file left by
  a crash.
- **Bottom.**  The v1beta1 platform loader validates the whole platform
  instance before it decodes `holos`, fields that `holos` does not export
  included, and requires `holos` to exist with kind `Platform` and
  apiVersion `v1beta1`.  A field outside `holos` that is bottom and that a
  guard or comprehension reads would otherwise select no component and exit
  0.  An empty platform, or a selector that matches nothing, still renders
  nothing and succeeds.
- **Compile errors.**  A compile failure skips the components after it in
  key order that have not started, never one before it, so the error
  reported is the one of the smallest failing component key.
- **Memory.**  The engine holds every component's TaskSet or BuildPlan and
  its artifact store until the render ends, where a `holos render component`
  subprocess gave its memory back when it exited.  Peak memory grows with
  the size of the platform, not only with `--concurrency`.
- **Output.**  Each component's command stderr goes to the parent's stderr
  one whole line at a time, prefixed with its component key.  A disabled
  component, or one with no tasks, is not reported rendered.  Holos logs
  "rendered `<component>`" after it wrote the component's artifacts, so a
  render that fails in a task logs none.  The time in
  "rendered `<component>` in `<duration>`" starts when the component's
  first node runs and ends when its last node completes, so it is
  the component's own work, not the compile phase every component shares.
  The render ends with one line, `rendered platform: <n> tasks, <m> ran,
  <k> reused a run, in <duration>`, where `<n>` counts every node of the
  graph, vendor and opaque nodes included, and `<m>` is `<n>` less `<k>`.
- **Task identity.**  `internal/identity` computes the identity of
  identity.md I1 to I4 with the JCS library `github.com/gowebpki/jcs`, and
  is the helper I8 names.  The engine wraps the run of each v1beta1 task
  inside its own node with the memo of I5, which shares only the tasks with
  `dedupe: true`, so a task that takes another's
  output still completes its node and its component.  The options are the
  JSON cue exports for each task when the component compiles.  The memo
  holds a copy of the output of the task that ran until the render ends,
  and each task that shares the run gets a copy of its own, so a shared
  output costs one extra copy of its bytes for the render, on top of the
  memory note above.  The Kustomize check of I6 is
  stricter than written, which costs a share, never correctness:
  - an entry of `resources`, `components` or `crds` must name a file, a
    store file that is a declared input or under one, or a key of `files`.
    kustomize reads a directory entry as a kustomization root, and a name
    shaped like `github.com/org/repo` as a git remote;
  - an input or `files` key that holds a kustomization file of its own
    (`kustomization.yaml`, `kustomization.yml` or `Kustomization`, in any
    case) runs alone, since kustomize reads its fields unchecked;
  - a `files` key that is not a clean relative path runs alone;
  - a generator's `env` is checked as a path, as `files` and `envs` are;
  - a path holding `?` or `\` runs alone.

  An entry of `patchesStrategicMerge` that holds a newline is inline patch
  content.
- **Resources order.**  A `Resources` task writes its resources sorted by
  kind, then by label, so its output bytes, and the identity of each task
  that reads them, are the same on each run.  It followed map iteration
  order before.  v1alpha5 and v1alpha6 are unchanged.
- **Strings read back as written.**  A `Resources` task, a `Data` task that
  writes YAML, the values of a Helm task and the kustomization of a Kustomize
  task are written with `go.yaml.in/yaml/v3`.  The library before it, `gopkg.in/yaml.v3`, lost the
  first newline of a string.  The new one still writes a block that no reader
  takes for a string of several lines that starts with a tab, and in a list
  also for one that starts with a space or a newline, so `quoteBlocks` puts
  those in double quotes.

## Migration

Mixed platforms holding v1alpha5 and v1alpha6 components render under the
same DAG: each legacy component becomes one opaque "render component" node,
per the [rendering-migration.md](rendering-migration.md) sibling chapter.
