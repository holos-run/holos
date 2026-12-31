# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Holos is a configuration management tool for Kubernetes that implements the rendered manifests pattern using CUE. It unifies Helm charts, Kustomize bases, and raw Kubernetes manifests into a single, declarative pipeline.

### Core Flow
```
Platform → Components → TaskSet (v1beta1) or BuildPlan (v1alpha5, v1alpha6) → Tasks → Manifests
```

A v1beta1 component produces a `TaskSet`, a DAG of tasks.
`internal/component/v1beta1` derives each TaskSet's `Graph` (schema.md D1) and
runs its tasks.  `internal/dag` is the scheduler: Kahn's algorithm over a
min-heap ready queue by ID, bounded concurrency, fail fast.  v1alpha5 and
v1alpha6 components produce a `BuildPlan` of generators, transformers and
validators.

`holos render platform` renders a v1beta1 platform in one process with the
platform DAG engine, `internal/platform/v1beta1/engine` (rendering.md Phase 2):
it compiles every component in a goroutine with its own `cue.Context`, merges
the TaskSets into one graph keyed by canonical ID `<component-key>:<task>`,
adds one opaque node per v1alpha5 or v1alpha6 component and the chart pull
tasks (one per chart with `helm.pull.dedupe`, else one per Helm task), runs
the graph, and holds each Artifact sink in memory.  It then unifies the held
files with `spec.policy` of their component (resources.md, `internal/policy`),
and logs the names in the policies that select nothing.  A component with
`policyMode: "Required"` in the platform fails the render when it has no policy.
Tasks with `dedupe: true` and the same identity (identity.md, `internal/identity`) share one run within
a render; each gets its own copy of the output.  Only after every task
succeeded, and no policy refused a file, does the engine write the held artifacts, so a
failed render writes none (rendering.md R8).  It then prunes the files the previous manifest lists for a
selected component that the render did not write (manifest.md F7), then
writes `holos.manifest.json` and its sidecar at the root of the write-to
directory (manifest.md, `internal/manifest`); `holos render component` and
v1alpha5 or v1alpha6 platforms write none and prune nothing.  The render
holds a `flock` on the write-to directory itself from after the compile,
before it reads the previous manifest, until it wrote the sidecar
(`manifest.Lock`).  A
v1alpha5 or v1alpha6 platform keeps one `holos render component` subprocess
per component.  `holos render component` runs one v1beta1 component with
`(*TaskSet).Build` on the same scheduler, and holds its writes in the same way
(`(*TaskSet).WriteHeld`).

## API Versions

- **v1beta1 is the development target.**  Build new functionality against the
  v1beta1 packages: `api/core/v1beta1`, `api/author/v1beta1`,
  `internal/component/v1beta1`.
- v1alpha5 and v1alpha6 are kept for backward compatibility.  Do not change
  them.  A v1alpha6 platform renders as it did before v1beta1.
- One platform can mix components of different API versions.  A component
  without a `typemeta.yaml` is v1alpha5.

### The compatibility boundary

The type meta switches are the compatibility boundary.  The rule: v1beta1 must
have its own case at each switch, and the code below a v1beta1 case must share
nothing with v1alpha6.  Add v1beta1 behavior below its own case; never change
a v1alpha5 or v1alpha6 path to make room for it.

- Platform: `(*Platform).Load` in `internal/platform/platform.go` maps a missing
  `typemeta.yaml` (empty apiVersion) to v1alpha5, then has one case each for
  v1alpha5, v1alpha6 and v1beta1 (`internal/platform/v1beta1`), and fails on any
  other value, naming the file and the supported versions.
- Component: `(*Component).TypeMeta(platformAPIVersion)` reads `typemeta.yaml`
  (default v1alpha5).  In a v1beta1 platform the engine warns once, listing
  every component whose file is missing.
  `Render` sends v1beta1 to `renderBeta1` (TaskSet) and v1alpha6 to `render`
  (BuildPlan); `BuildPlan` has its own `case "v1beta1"`.  The engine has its
  own version switch (`load` in `internal/platform/v1beta1/engine/compile.go`)
  and its own lock-free loader (`BuildValue` in `internal/component/v1beta1`);
  the v1alpha5 and v1alpha6 loaders keep their `cueMutex`.
- Render: `(*renderPlatform).Run` in `internal/cli/render/render.go` sends a
  v1beta1 platform to the engine; other platforms keep the subprocess loop.
- Show: `(*showBuildPlans).Run` in `internal/cli/show.go` checks the kind in each
  version's own case; v1beta1 decodes a `v1beta1.TaskSet`.
  `(*showResources).Run` takes a v1beta1 platform only, and runs the engine up to
  the policy (`engine.Resources`).
- `(*Compiler).Run` in `internal/compile/compile.go`, the JSON compiler
  subprocess, accepts only v1alpha6 `BuildPlanRequest`s and rejects v1beta1 in
  its own case.

## Design Authority

`doc/design/v1beta1/` is the design authority for v1beta1.  Start at its
`README.md` (document map, layer model, acceptance criteria), then read the
chapter for the work:

- `schema.md` — TaskSet, Task and Command core schema
- `rendering.md` — parallel compile and the platform-wide DAG (Phase 2)
- `rendering-migration.md` — v1alpha5 and v1alpha6 components in the platform DAG
- `identity.md` — task identity and dedupe
- `manifest.md` — `holos.manifest.json` and pruning
- `resources.md` — the policy on the final files (built for Kubernetes objects and data files)
- `modules.md` — CUE module packaging and distribution
- `use-case.md` — canonical management-cluster use case

The Go tooling knows only Platform and Component.  Profile and Role are CUE
conventions and must not appear in Go.

## Key Commands

```bash
# Development
make build         # Build the binary
make install       # Install binary (REQUIRED before testing holos commands)
make test          # Run all tests
make fmt           # Format Go code
make lint          # Run linters
make coverage      # Generate coverage report

# Documentation
make update-docs   # Update generated docs

# Usage (run 'make install' first to test code changes)
holos render platform    # Render entire platform
holos render component   # Render single component
holos show buildplans    # Show build plans
holos show resources     # Show what each policy is unified with, Secrets too
holos init platform v1beta1   # Initialize a new v1beta1 platform
```

## Architecture

### Directory Structure
- `/api/core/` and `/api/author/` - API definitions for v1alpha5, v1alpha6 and v1beta1
- `/cmd/` - CLI entry point
- `/internal/cli/` - Command implementations
- `/internal/component/` - Component type meta dispatch, one package per API version (`platform/` is a CUE test fixture, not a package)
- `/internal/platform/` - Platform type meta dispatch (packages for v1alpha5, v1alpha6 and v1beta1)
- `/internal/generate/` - Platform and component templates for `holos init`

### Key Files
- `/internal/platform/platform.go` - Platform version switch
- `/internal/component/component.go` - Component version switches
- `/internal/component/v1beta1/` - TaskSet graph (`graph.go`), task kinds (`task.go`, `helm.go`) and atomic sinks (`sink.go`)
- `/internal/modcheck/` - Signatures, digests and versions of CUE modules (modules.md M8).  Every `load.Instances` call goes through `modcheck.UseSum`, or changed module content renders
- `/internal/policy/` - Unifies the final files of a component with its policy (resources.md)
- `/internal/dag/` - Graph and scheduler shared by a component and the platform
- `/internal/platform/v1beta1/engine/` - Platform DAG engine for a v1beta1 platform
- `/api/core/*/types.go` - API type definitions

## CUE Patterns

A v1beta1 component needs three files.  `typemeta.yaml` declares the version:
```yaml
apiVersion: v1beta1
kind: TaskSet
```
`typemeta.cue` embeds it and takes the build context tag, without which the
render fails with `no tag for "holos_build_context"`:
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
The component itself exports a TaskSet:
```cue
package holos

Component: #Kubernetes & {
	Resources: ConfigMap: example: {
		apiVersion: "v1"
		kind:       "ConfigMap"
		metadata: name: "example"
		data: greeting: "hello"
	}
}
holos: Component.TaskSet
```
See `cmd/holos/tests/v1beta1/schemas/render.txt` for the full example.

## Testing

- Unit tests: `*_test.go` files colocated with source
- Integration tests: `/cmd/holos/tests/`
- Example platforms: `/internal/testutil/fixtures/`
- Run single test: `go test -run TestName ./path/to/package`
- Tests that exec holos find it with `util.Executable()`, which falls back to
  `holos` on PATH.  Run `make install`, or put a fresh build first on PATH,
  before `make test`; a stale binary fails `TestShowBeta1`.

## Development Patterns

1. Error handling: Prefer `errors.Format()` from `/internal/errors/` over `fmt.Errorf()`
2. Logging: Use structured `slog`, get logger with `logger.FromContext(ctx)`
3. CLI commands: Follow Cobra patterns in `/internal/cli/`
4. CUE formatting: Always run `cue fmt` on CUE files
5. Go formatting: Always run `go fmt` on go files
6. Develop against v1beta1 packages.  Leave v1alpha5 and v1alpha6 unchanged.
7. Booleans: A Go bool field or CLI flag defaults to false, so its zero value must carry the default meaning.  Name a bool so that false is the default behavior, such as `dedupe`, which is opt-in: a task runs alone unless it sets `dedupe: true`.
8. Commits: Use the package name as the first word in the commit, lower case.  Commit without asking permission.  Always commit with `git commit -s`, so each commit has the DCO sign-off that the required `dco / dco` check looks for.  Always run `make lint` and `make test` before committing.

## Version Management

- Version files: `/version/embedded/{major,minor,patch}`
- Bump version: `make bump`
- API versions: v1beta1 (development), v1alpha5 and v1alpha6 (backward compatibility, unchanged)

## Key Concepts

- **Component types**: v1beta1 keeps the Helm, Kustomize and Kubernetes author types (`api/author/v1beta1/definitions.go`), each producing a TaskSet
- **Platform**: Top-level configuration containing all components
- **Component**: Unit of configuration (DAG of Tasks producing deployment configs for one component)
- **TaskSet**: DAG of Tasks (Similar to how make tasks behave).  Replaces BuildPlan in v1beta1.
- **BuildPlan**: Instructions for building a v1alpha5 or v1alpha6 component.
- **Generator**: Creates manifests (Helm, Kustomize, etc.) in a v1alpha5 or v1alpha6 BuildPlan
- **Transformer**: Modifies generated manifests in a v1alpha5 or v1alpha6 BuildPlan
- **Validator**: Validates final manifests in a v1alpha5 or v1alpha6 BuildPlan

## Resources

- v1beta1 design: `/doc/design/v1beta1/`
- Tutorials: `/doc/hugo/<version>/tutorial/` (see `/doc/hugo/README.md`)
- Docs publishing: holos.run publishes `/doc/hugo` at `/docs/holos/` under the [docsite contract](https://github.com/holos-run/holos.run/blob/main/docs/contract.md).  Run `go tool docsite check doc/hugo` after a docs change.
- Platform templates: `/internal/generate/platforms/`
- Test fixtures: `/internal/testutil/fixtures/`
- Core schemas: `/api/core/` (Abstraction over low level data pipeline tasks)
- Author schemas: `/api/author/` (User facing abstractions over core Schemas)
