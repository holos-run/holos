# Manifest: Managed Files and Pruning

This chapter specifies `holos.manifest.json`, the file in which a render of
a v1beta1 platform records every file that holos manages, and the pruning
that uses it to remove the files a component no longer renders.  The
manifest fixes its own bytes, so a unified diff of it is readable and its
digest is reproducible, and a top-level `tree` digest covers the managed
files.  The decisions
([F1](#f1-location-and-header)–[F8](#f8-the-order-of-writes)) are cited as
`manifest.md#f1-location-and-header` and so on.  The chapter builds on
[rendering.md](rendering.md) (the sinks and
[R8](rendering.md#r8-failure-semantics)'s atomic writes) and on
[identity.md](identity.md) (the task identity that each entry records).

## Before: no record of what holos wrote

A render writes files under the write-to directory (`deploy` by default)
and keeps no record of them.  A file that a component stops rendering, or
the files of a component removed from the platform, stay on disk until
someone deletes them, so repositories run `rm -rf` on part of the deploy
tree before each render.  Nothing states which files holos owns, so no tool
can verify a render without rendering again.

## The manifest

### F1: Location and header

**Decision: holos writes `holos.manifest.json` at the root of the write-to
directory.  It has `apiVersion: v1beta1` and `kind: Manifest`, then `tree`,
then `entries`, and no holos version and no time.**

The schema lives in `api/core/v1beta1`.  The definitions below are
normative; their field order is the key order of the file
([F2](#f2-byte-format)).

```go
// Manifest lists every file that holos manages under the write-to
// directory.
type Manifest struct {
	// APIVersion represents the versioned schema of the resource.
	APIVersion string `json:"apiVersion" yaml:"apiVersion" cue:"\"v1beta1\""`
	// Kind represents the type of the resource.
	Kind string `json:"kind" yaml:"kind" cue:"\"Manifest\""`
	// Tree is the tree digest of the managed files (F5).
	Tree string `json:"tree" yaml:"tree"`
	// Entries lists one entry per managed file, sorted by path (F3).
	Entries []ManifestEntry `json:"entries" yaml:"entries"`
}

// ManifestEntry represents one managed file.
type ManifestEntry struct {
	// Path is relative to the write-to directory (F3).
	Path string `json:"path" yaml:"path"`
	// Digest is an in-toto DigestSet of the file's bytes.
	Digest Digest `json:"digest" yaml:"digest"`
	// Component is the key of the component instance that rendered the
	// file, as the platform's spec.components names it (schema.md D3).
	Component string `json:"component" yaml:"component"`
	// Task is the canonical ID of the task that produced the file.  A policy
	// may have changed the bytes after it (resources.md).
	// Empty for an opaque node (F4).
	Task string `json:"task,omitempty" yaml:"task,omitempty"`
	// Identity is the identity of that task (identity.md I1), or its user
	// identity string (I9).  Empty for an opaque node and for a task that
	// runs alone (F4).
	Identity string `json:"identity,omitempty" yaml:"identity,omitempty"`
}

// Digest represents an in-toto DigestSet.
type Digest struct {
	// SHA256 is the lowercase hex sha256.
	SHA256 string `json:"sha256" yaml:"sha256"`
}
```

`apiVersion: v1beta1` has no API group, the same form as `TaskSet`, which is
the holos convention.  The header holds no holos version and no time, so the
bytes depend only on the managed files and the tasks that wrote them.  A
holos upgrade that renders the same files writes the same manifest.

The digest is always the DigestSet object `{"sha256": "<hex>"}`, never the
`sha256:<hex>` string, so the two forms are never mixed.

### F2: Byte format

**Decision: the specification fixes the bytes of the pretty-printed file.**

- UTF-8, with no byte order mark.
- A two-space indent, one key per line, as Go's `json.Encoder` writes with
  `SetIndent("", "  ")`.
- The key order of [F1](#f1-location-and-header): `apiVersion`, `kind`,
  `tree`, `entries`; and in each entry `path`, `digest`, `component`,
  `task`, `identity`.  `task` and `identity` are left out when empty.
- LF line endings, and one final newline.
- Go string escaping with `SetEscapeHTML(false)`: `<`, `>` and `&` are
  written as they are, while `"`, `\`, control characters, U+2028 and
  U+2029 are escaped as `encoding/json` escapes them.  A path can hold none
  of `\` and the control characters ([F3](#f3-paths)), so in a path only
  `"`, U+2028 and U+2029 are escaped; other strings, such as a component
  key, follow the general rule.
- An empty manifest has `"entries": []`.

The sidecar digest ([F6](#f6-sidecar-digest)) covers these exact bytes, so
two implementations that follow this list agree on it.

RFC 8785 (JCS) and TUF canonical JSON are not used.  Both give one line with
no whitespace, so every change is a change to the whole file.  OCI and DSSE
digest the exact bytes they store and never canonicalize; a fixed
pretty-print format follows that practice and keeps diffs readable.  The
task identity, which nobody diffs, does use JCS
([identity.md I1](identity.md#i1-identity-encoding)).

The manifest holds no digest of itself.  A digest over the whole file
cannot be stored in that file, and a digest over part of the file is hard
to check with standard tools.  The sidecar holds it instead.

### F3: Paths

**Decision: paths are relative to the write-to directory and use `/`, with
no `./`, no `..` element and no leading `/`.  Entries are sorted by the raw
bytes of their paths.  A path that contains a newline, a backslash or any
other control character is an error.**

A path `p` is valid UTF-8, equals `path.Clean(p)` (so it has no empty
element, no `.` or `..` element and no trailing `/`), and passes
`filepath.IsLocal` once converted with `filepath.FromSlash`.  It holds no
`\`, no C0 control character (U+0000 to U+001F) and no DEL (U+007F).  Two
entries with the same path are an error.  Sorting by raw bytes, as Go's
`sort.Strings` does, gives one order on every platform and in every locale.

The character rule keeps every tool in agreement.  A newline would break
the line format of the tree digest ([F5](#f5-tree-digest)) and of the
sidecar.  GNU `sha256sum` escapes a file name that holds a `\` or a
newline, and prefixes its line with `\`, so its output would no longer be
the tree lines.  `\` is a separator on Windows, and control characters
reach the JSON as escapes that other tools decode differently.  A sink that
would write such a path fails the render.

`holos.manifest.json` and `holos.manifest.json.sha256` at the root are
reserved: a sink that declares either path fails at graph build, naming
its canonical ID.

### F4: Entries

**Decision: each managed file has one entry.  An entry of a v1beta1 task
carries the canonical task ID and the task identity.  An entry of an opaque
node carries the component only.**

- **v1beta1.**  `task` is the canonical ID
  ([D3](schema.md#d3-task-naming-and-namespacing)) of the task whose
  output the `Artifact` sink holds: the producer of the sink's input, not
  the sink, which copies bytes and runs alone.  The policy of
  [resources.md](resources.md) may change the bytes after that task, and the
  entry still names the task.  Each file names its own
  producer, the task whose output is the file's store path or a directory
  above it, so the files of a directory input that several tasks built
  name different tasks.  A file no task produced, one the component loaded
  from its own directory, names the sink.  `identity` is that
  task's identity, so the entries of files that came from one shared run
  show the same identity.  For a task that shares under a user identity
  ([identity.md I9](identity.md#i9-a-user-identity)) it is that string as
  written.  A task that runs alone
  ([identity.md I6](identity.md#i6-tasks-that-run-alone)) has no identity,
  and its entries carry `task` only.
- **Opaque node.**  A v1alpha5 or v1alpha6 component has no tasks and no
  identity ([rendering-migration.md](rendering-migration.md)), so its
  entries carry `path`, `digest` and `component`.
- **Digest.**  The digest is of the bytes that holos holds and then writes
  ([F8](#f8-the-order-of-writes)), not of what is on disk afterward.
- **Directory artifact.**  A sink that writes a directory gives one entry
  for each regular file under it, each with the `task` and `identity` of
  its own producer.

`component` is the key of the component instance in the platform's
`spec.components` ([D3](schema.md#d3-task-naming-and-namespacing)), the
same key that prefixes the canonical task ID.  It is not the component
path: a platform that renders one component on several clusters lists the
same path once per cluster, so only the key tells the instances apart.
`--selector` is a label selector: it matches labels, and the keys of the
instances it selects are what pruning compares with `component`
([F7](#f7-pruning-rules)).  The file path already says where the file is.

The identity changes whenever an input changes, even when the output bytes
stay the same; it is kept anyway, because it is how a reader sees which
files one run produced.

### F5: Tree digest

**Decision: `tree` is the lowercase hex sha256 over the lines
`<hex>  <path>\n`, one for each entry, in entry order.**

`<hex>` is the entry's `digest.sha256`, two spaces separate it from the
path, and each line ends in LF.  This is the in-toto `dirHash` form: Go's
`golang.org/x/mod/sumdb/dirhash` Hash1 computes the same sha256, but prints
it as `h1:` and base64, so holos prints hex.  The manifest and its sidecar
are not entries, so they are not part of the tree.  With no entries, the
tree is the sha256 of no bytes,
`e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`.

The tree means "this set of files with this content".  It does not change
when only the manifest's formatting, a task ID or an identity changes, and
after a render of every component it can be computed again from disk with
standard tools (see the [worked example](#worked-example)).  After a render
with `--selector`, the entries of the other components are carried over
from the previous manifest ([F7](#f7-pruning-rules)) and are not hashed
again, so if one of those files was changed by hand, the tree describes
the recorded content, not the disk.

### F6: Sidecar digest

**Decision: `holos.manifest.json.sha256` holds the sha256 of the exact
manifest bytes, in the GNU `sha256sum` form
`<lowercase hex>  holos.manifest.json\n`.**

`sha256sum -c holos.manifest.json.sha256`, run in the write-to directory,
checks it, and the SLSA generic generator can read it.  The sidecar means
"these exact manifest bytes"; the tree means "these files".  Signing and
attestation tools can use either: cosign can `sign-blob` or `attest-blob`
the manifest, and an in-toto statement can name a `dirHash` subject or one
subject for each entry.  SBOM, signing and attestation are not part of this
design.

## Pruning

### F7: Pruning rules

**Decision: after a render, holos deletes each file that the previous
manifest lists for a selected component and that this render did not
write, even when the file was changed by hand, with a warning.  The first
render, with no previous manifest, prunes nothing.**

Holos owns exactly the paths that a manifest listed.  The rules:

1. **Read and check the previous manifest first.**  Before any task runs,
   holos reads `holos.manifest.json` through an `os.OpenRoot` of the
   write-to directory.  None means a first render: prune nothing.  The
   file comes from disk, so holos does not trust it: each entry must pass
   the rules of [F3](#f3-paths) again, `filepath.IsLocal` included, and
   must not name the manifest or its sidecar.  A manifest that does not
   parse, or an entry that breaks a rule, fails the render with the file
   and the entry.  Deleting the manifest starts over from a first render,
   but holos then no longer prunes the stale files it listed, so the error
   says to restore it with `git checkout` instead.  A manifest with Git
   conflict markers is resolved with one render for each side: take both
   manifest files from one side and render, then from the other side and
   render again, so each render prunes the files its side lists.  The
   error says so.  A sidecar that does not match warns and changes
   nothing else.
2. **Selected components only.**  The stale set is the entries whose
   component key names a component instance selected in this render and
   whose path this render did not write.  With no `--selector`, every
   component is selected, so the files of a component removed from the
   platform are stale.  With a selector, the entries of the other components
   are left alone and carried into the new manifest as they are.  A path
   that this render wrote belongs to its new writer, whatever the old entry
   said.
3. **Delete through the root, regular files only.**  A path in this
   render's written set is never deleted.  For each stale path, holos
   checks each parent element with `Lstat` through the `os.Root`, and
   refuses the path with a warning, leaving it and dropping its entry, if
   any parent is a symlink or not a directory; a missing parent means the
   path is already gone.  Then holos calls `Lstat` on the path itself.  A
   path that does not exist is skipped (ENOENT is ignored).  A path that is
   not a regular file, such as a symlink or a directory, is left in place
   with a warning, and holos stops owning it.  A regular file is read and
   hashed: when its sha256 is not the recorded digest, holos warns that the
   file was changed by hand and is being deleted, naming the path.  Then holos removes it.  Holos
   never calls `RemoveAll`.
4. **Remove emptied directories.**  After a delete, holos removes each
   parent directory that is now empty, up to but not including the
   write-to directory, and stops at the first one that is not empty.

Deleting a file that was changed by hand loses the edit.  The gain is a
clean tree: the deploy tree holds only what the platform renders, and the
warning says what happened.

### F8: The order of writes

**Decision: only after every task succeeds does holos write the artifacts,
then prune, then write the manifest, then the sidecar.**

Holos holds each artifact in memory until the last task succeeded, unifies it
with the policy of its component
([resources.md V3](resources.md#v3-the-policy-of-a-taskset)), then writes
them ([R8](rendering.md#r8-failure-semantics)).  After the last artifact,
holos prunes ([F7](#f7-pruning-rules)), then writes the manifest, then the
sidecar.  Each write materializes a temporary file under the write-to
directory and renames it into place through the `os.Root`.

A failed task writes and prunes nothing and leaves the previous manifest, which
still lists every path that holos owned, so the next render prunes what
this one would have.  A crash between the manifest and the sidecar leaves a
sidecar that does not match: `sha256sum -c` reports it, and the next render
writes both again.

## Worked example

A platform renders `components/valkey` on two clusters, as the component
instances `east:valkey` and `west:valkey`: one path, two keys.  Both render
the `valkey` chart with the values of the [identity.md worked
example](identity.md#worked-example-two-components-share-one-render), so
their `helm` tasks have the same identity and `helm template` runs once.
Each instance's `deploy` sink writes
`clusters/<cluster>/components/valkey/valkey.gen.yaml`.  Both files hold the
same bytes:

```yaml
---
# Source: valkey/templates/configmap.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: valkey
data:
  maxmemory: "256mb"
```

A v1alpha6 component, instance `east:legacy`, is an opaque node and writes
`clusters/east/components/legacy/legacy.gen.yaml`:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: legacy
```

The render writes `deploy/holos.manifest.json`:

```json
{
  "apiVersion": "v1beta1",
  "kind": "Manifest",
  "tree": "af80da0e5fcde35aa364d065430149892487a2f71d7396adfcf7c042a9f40bae",
  "entries": [
    {
      "path": "clusters/east/components/legacy/legacy.gen.yaml",
      "digest": {
        "sha256": "98030662fb34d155edfdd255f7102b9b150a5c7fdd2e8802e2301a9c77d1056c"
      },
      "component": "east:legacy"
    },
    {
      "path": "clusters/east/components/valkey/valkey.gen.yaml",
      "digest": {
        "sha256": "b58fe32da957b7066543a116e065dc69ba1fe83ab23def14c24be4303df001d7"
      },
      "component": "east:valkey",
      "task": "east:valkey:helm",
      "identity": "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78"
    },
    {
      "path": "clusters/west/components/valkey/valkey.gen.yaml",
      "digest": {
        "sha256": "b58fe32da957b7066543a116e065dc69ba1fe83ab23def14c24be4303df001d7"
      },
      "component": "west:valkey",
      "task": "west:valkey:helm",
      "identity": "c128b3717eef5746ef2a2f0f276d789a2eeab1d06019849bd768c966a080cc78"
    }
  ]
}
```

The two valkey entries have the same identity, because one run produced
both.  Their task IDs, `east:valkey:helm` and `west:valkey:helm`, split at
the last colon into the component key and the task name (D3).  The legacy
entry has no task and no identity.  The render then writes
`deploy/holos.manifest.json.sha256`:

```text
a10f5fe38a276ddb55d4a9720f19c40e6fe15edd7d874bb8c02fff145e4c7aa3  holos.manifest.json
```

Both digests can be checked from the write-to directory with standard
tools:

```console
$ cd deploy
$ sha256sum -c holos.manifest.json.sha256
holos.manifest.json: OK
$ jq -j '.entries[].path + "\u0000"' holos.manifest.json | xargs -0 sha256sum | sha256sum
af80da0e5fcde35aa364d065430149892487a2f71d7396adfcf7c042a9f40bae  -
```

The second command hashes the files in entry order, which `sha256sum`
prints as the tree lines of [F5](#f5-tree-digest).

If the next render drops `east:legacy` from the platform, its entry is
stale: holos deletes `clusters/east/components/legacy/legacy.gen.yaml`,
then the empty `clusters/east/components/legacy` directory, then writes a
manifest with two entries.  With a `--selector` that selects only the
`west` cluster's instances, the `east:legacy` entry is not stale, and the
new manifest carries it unchanged.

## Implementation notes

`internal/manifest` encodes, checks, reads and writes the manifest and its
sidecar; the engine, `internal/platform/v1beta1/engine` (`manifest.go`),
gathers the entries and decides what carries over.  These choices fill what
the decisions leave open:

- **Scope.**  Only `holos render platform` of a v1beta1 platform writes a
  manifest.  `holos render component` writes none, and neither does a
  v1alpha5 or v1alpha6 platform.  An empty platform, or a selector that
  matches nothing, still writes one.
- **Entries.**  A v1beta1 sink holds its final path and the bytes of its file,
  or of each file of a directory artifact.  Once every task succeeded, and
  before the first write, holos hashes the held bytes.  The task of an entry is the producer
  of the file's store path: the task whose output is that path or a
  directory above it, so the files of a directory input built by several
  tasks name each its own producer.  A sink whose input no task produced, a
  file loaded from the component directory, names the sink, which runs
  alone, so the entry has no identity.  The engine records each task's
  identity when it computes it at dispatch.  An opaque node holds each file
  its store saves.
- **Paths.**  A v1beta1 sink whose final path breaks F3, or names the
  manifest or its sidecar or a path under them, fails at graph build,
  naming its canonical ID.  A v1alpha5 or v1alpha6 component that declares
  the manifest or its sidecar fails there too.  A file under a directory
  artifact, or a file an opaque node saves, is checked after the tasks ran and
  before the first write: a path that breaks F3 fails the render, and holos
  writes nothing.
- **Previous manifest.**  It is read under the lock, after the components
  compile and before any task runs.  Holos decodes it strictly: an unknown
  field, a key that differs from its field name in case, a key repeated in
  one object, data after the object, another `apiVersion` or `kind`, an
  entry whose digest is not 64 lowercase hex digits, an entry with no
  component, or an entry under the path of another fails the render, like
  a broken path rule.  `holos.manifest.json` rejects the same entries when
  it is built.  A missing sidecar, a sidecar that does not match, and a
  `tree` that is not the digest of the entries each warn.
- **Replaced entries.**  A previous entry that this render replaced is
  dropped, whatever its component: one at a path this render wrote, at or
  under a directory artifact this render wrote or removed (an empty
  directory input written in place), under a file this render wrote, or
  above a file this render wrote.
- **Selector.**  The components are a subset when `--selector` is given at
  all.  A previous entry of a component not selected, and not replaced, is
  carried over.  A disabled component (`spec.disabled`) is selected and writes
  nothing, so the files it wrote before are pruned.
- **Pruning.**  The engine computes the stale entries after every task
  succeeded and deletes their files before it writes the manifest; a failed
  render never reaches the step.  Each stale path is checked again against
  F3 and the reserved names, so the manifest, its sidecar and their
  temporary files are never touched, and every operation goes through an
  `os.Root` of the write-to directory.  The root stops a path or symlink
  from escaping the directory, not a concurrent writer with write access to
  it that swaps a checked parent for a symlink within it; the lock keeps
  other holos processes out.  The parent walk and the `Lstat` of F7 rule 3
  decide what is deleted.  A stale path that is another name of a file this
  render wrote or carried over, or of the manifest's own files, is not
  deleted: on a case-
  or normalization-insensitive filesystem `Foo.yaml` can be the `foo.yaml`
  just written.  Holos compares files by identity, the device and inode on
  Unix, and elsewhere a case-folded NFC path confirmed with `os.SameFile`
  and then a scan of every owned file, and drops such an entry with an info
  line that names both paths.  A file is hashed as it is streamed,
  then removed with `Root.Remove`; a digest that is not the recorded one
  warns with the path, both digests and `recover it with git checkout`, and
  a file that cannot be read is deleted with a warning too.  A stale file
  that is already gone, or that `Root.Remove` finds gone, is not counted.
  After each stale path, its parents are checked with `Lstat` and removed
  with `Root.Remove`, which fails on a directory that is not empty, deepest
  first, passing over a parent already gone, stopping at the first failure
  and never at the write-to directory itself.  A stale entry is dropped
  from the new manifest when its file was deleted, was gone, or was refused
  with a warning.  A file that could not be checked or deleted is not a
  render failure: holos warns, keeps its entry so it still owns the file
  and the next render tries again, and goes on to write the manifest.  An
  info line names each pruned file, a debug line each removed directory,
  and the render's summary line counts the pruned files when there are
  any: `rendered platform: N tasks, M ran, K reused a run, pruned 2 stale
  files, in 1.2s`.  The hand-edit warning is one line:
  `pruned stale file <path> of component <key>, which was changed by hand:
  sha256 <now>, recorded <manifest>; recover it with git checkout`.
- **`--no-prune`.**  `holos render platform --no-prune` skips pruning for
  one render; the flag defaults to false.  Holos deletes nothing, and the
  new manifest keeps every stale entry, so the next render without the
  flag prunes those files.  Each stale path is checked through the
  `os.Root` with the parent walk of F7 rule 3, and an entry is dropped
  where pruning would drop it: a file that is gone with a debug line, a
  file that is another name of a file this render owns with an info line
  naming both, and a path under a parent that is a symlink or not a
  directory, or that is not a regular file, with a warning that gives the
  reason.  `--no-prune` removes no directory, so the directories a gone
  entry left empty stay in place.  A kept entry is re-hashed
  from disk, so the manifest records the file as it is now.  A kept file
  whose digest is not the recorded one warns at once, with both digests and
  `the next render without --no-prune deletes it`, because the next prune
  sees the new digest and does not warn again.  A file that cannot be
  checked keeps its entry unchanged, with a warning.  An info line names
  each kept file, and the summary line counts them: `kept 1 stale file
  (--no-prune)`.  A v1alpha5 or v1alpha6 platform prunes nothing, so it
  ignores the flag with a debug line.
- **Messages.**  At info level the render names the manifest it wrote,
  relative to the platform root: `wrote deploy/holos.manifest.json: 4176
  entries, tree <hex>`.  The console log format, the default, prints each
  warning with the prefix `warning: `, so it does not read like an info
  line; the `text` and `json` formats carry the level as before.
- **Writes.**  Each file is written as `<name>.holos-new` through an
  `os.Root`, synced, and renamed into place; then the write-to directory is
  synced, best effort.  The two temporary names are reserved like the
  manifest and its sidecar.
- **Lock.**  `holos render platform` of a v1beta1 platform takes an
  exclusive lock on the write-to directory once its components compiled,
  which writes nothing there, so the CUE evaluation of two renders runs at
  once.  It holds the lock from before it reads the previous manifest,
  which pruning acts on, until it wrote the sidecar, so every sink write,
  the prune and both manifest writes happen under it.  The lock is
  `flock(2)` with `LOCK_EX` on a descriptor of the write-to directory
  itself, opened read-only, which works on Linux, macOS and the BSDs on the
  local filesystem of a Git checkout.  It creates no file, so nothing shows
  in `git status`, in the manifest or in pruning, and no name is reserved
  for it.  The kernel releases it when the holding process exits, so a lock
  cannot go stale, and the descriptor is close-on-exec, so a command a task
  runs does not inherit it.
  The directory is made first if it is missing, and removed again while it
  is empty when the lock is released or cannot be taken, so a failed first
  render leaves none.  A waiter that then locked the removed directory sees
  that it is no longer the one at the path, opens the one there, and tries
  again at its next tick.
  A second process that finds the lock logs the directory once, tries
  again every 100ms, stops when its context is canceled, and fails after
  10 minutes with a message that names the directory, says the lock
  releases when its holder exits, and suggests `lsof <dir>` to find the
  holder.  There is no flag.
  On Windows holos takes no lock and logs that at debug level.  A
  filesystem that refuses `flock`, such as some NFS mounts, gets no lock
  and a warning, and the render goes on as before the lock existed.
  `holos render component` and a v1alpha5 or v1alpha6 platform take no
  lock: they write no manifest and prune nothing.

## Not in this chapter

Separate work specifies:

- how to resolve a merge conflict on the manifest, and the risk of an
  Argo CD Application whose path is the write-to directory, which the
  user guide `doc/hugo/v1beta1/upgrade.md` covers;
- a CI check that runs `sha256sum -c` on the sidecar.
