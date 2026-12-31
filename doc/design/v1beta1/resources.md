# Resources: The Policy on the Final Files

This chapter specifies the last step of a render.  Holos loads each final
file of a component into CUE, unifies it with the policy of that component,
and writes the result.  The chapter is the design authority for that step.
Its decisions ([V1](#v1-key-formats)–[V6](#v6-unification-by-downstream-modules))
are cited as `resources.md#v1-key-formats` and so on.  It builds on the
`Artifact` sink of [schema.md D2](schema.md#d2-artifact-writing) and on the
platform DAG of [rendering.md](rendering.md).

**Status: the policy is built,** in `internal/policy` and
`internal/platform/v1beta1/engine`.  Holos v0.110.0 is the first release that has it.
`holos show resources` ([V5](#v5-cli-surface)) is built too, and v0.111.0 is the
first release that has it.  Each CUE example was run with `cue` v0.17.1, the version that
the sites declare, and with v0.19.0-0.dev.0.20261204105454-efccc26b4e45, the
version in the `go.mod` of holos.  An example that needs another version
says which.

This design replaces an earlier one that was never built.  There the
platform named policy packages, which checked all components at once and
changed nothing.

## Before: nothing checks what is written

Tasks make objects, Kustomize patches them, and a command may split them
into files.  A site can check a value in CUE before those steps, and a later
step can undo what was checked.  A validator `Command` task reads the output
of other tasks, but each component has to add its own.  So a site cannot
say once what must be true of every file that it commits.

## The structure of a policy

<a id="the-round-trip-structure"></a>

**The final output is the output of the tasks, unified with the policy.**
`spec.policy` of a `TaskSet` holds the policy.  Its first key is the type of
the data:

```cue
package holos

holos: spec: policy: {
	// Kubernetes objects: <apiVersion>/<kind>, then <namespace>/<name>.
	object: ["apps/v1/Deployment"]: ["kube-system/coredns"]: spec: replicas: 3

	// Any other type: the path of the file.
	settings: ["projects/books.json"]: data: owner: string
}
```

A policy may add a field, give a default and check a value, since unification
does all three.  For Holos there is no difference between a policy that
says `replicas: 3` where the tasks wrote 3, and one that says it where they
wrote no replicas:

| Policy | The file has no `replicas` | The file has 2 | The file has 5 |
| -- | -- | -- | -- |
| `replicas: 3` | 3 is written | stops | stops |
| `replicas: >=3` | stops, since the result is not complete | stops | 5 |
| `replicas: *3 \| >=3` | 3 is written | stops | 5 |

"Stops" means that the render fails and writes no artifact.

- **Nothing changes a file after the policy.**  A patch that conflicts with
  the policy stops the render.
- **A policy selects objects and never makes one.**  Holos looks up what the
  policy has for each object that exists.  Every component of a site gets
  the same policy, so a rule for an object that a component does not have
  does nothing there.
- **A policy never changes which object it selected.**  So it cannot add a
  missing namespace, or change a name.
- **The scope is one component, and one object or one file in it.**  A rule
  that needs two objects, such as a Secret that needs an ExternalSecret, is
  not possible in a policy.

### V1: Key formats

**Decision: the first key is the type of the data.  Under `object` the next
two keys are the resource selector, `<apiVersion>/<kind>` and then
`<namespace>/<name>`, with the object directly below.  Under any other type
the next key is the path of the file, and the entry has `path`, `format` and
`data`.**

**Kubernetes objects.**

- **Kind**: the `apiVersion` of the object, a slash, and its `kind`, such as
  `apps/v1/Deployment`, `v1/Secret` or
  `gateway.networking.k8s.io/v1/HTTPRoute`.
- **Name**: `metadata.namespace`, a slash, and `metadata.name`, such as
  `vault/vault`.  An object without a namespace has its bare name as the
  key.  Holos reads this from the file and asks no cluster.  So a namespaced
  object whose file has no namespace has the bare name too, and a rule for
  both forms uses `[_]`.
- **No key is escaped.**  An `apiVersion` has at most one slash, and a kind,
  a namespace and a name have none.  An object that breaks this stops the
  render, since its keys could be those of another object.

These are the two keys that `constraints` and `patches` of a package have.
The path of the file is not part of them, since the policy belongs to one
component ([V3](#v3-the-policy-of-a-taskset)).

**Data files.**  Holos also writes files that are not Kubernetes objects,
such as the settings of a tool.  `type` on the `Artifact` task says what a
file is.  It is a name that the package or the site chooses.  Only `object`
has a meaning for Holos, and it is the default:

```cue
package holos

holos: spec: tasks: books: {
	kind:     "Artifact"
	inputs:   ["books.json"]
	artifact: {path: "projects/books.json", type: "settings"}
}
```

Any task can make the file.  A `Data` task writes it from a value in CUE
([schema.md](schema.md#data-files-from-cue)).  A rule selects such a file by its path:

```cue
package holos

holos: spec: policy: settings: ["projects/books.json"]: data: owner: string
```

| Field | Meaning |
| -- | -- |
| `path` | the final path of the file below the write-to directory, always with `/` |
| `format` | `json` or `yaml`: how Holos reads and writes the file |
| `data` | the content, and the only part that is written |

- **Holos fills in all three** for each file that exists.  So a policy can
  check `path` and `format`, and cannot change them.
- **`path` is the same as `artifact: path`.**  For an artifact that is a
  directory, the path of the file below it is added, and the type holds for
  each file in it.  An exact path that is not clean, such as
  `./books.json` or `../books.json`, stops the render when the policy loads,
  since no file has it.
- **`format` comes from the file name,** in lower case: `.json` is `json`, and `.yaml` and
  `.yml` are `yaml`.  `artifact: format` says it for another name.
- **A file of another format has no `data`,** such as a script.  A rule for
  its `path` works.  A rule that names `data` or `format` stops the render.
- **A YAML file with several documents stops the render** when a rule
  selects it, since `data` is one value.  An empty document does not count.
- **A field beside these three stops the render,** such as `owner: string`
  where `data: owner: string` was meant, since Holos would not write it.
- **A rule for a type is for `object` or for other types, and not for both,**
  since the keys below differ.  So a rule with `[_]` as the type stops the render, and
  `[!="object"]` selects every other type.

`data` is a field of its own, so that a rule can also speak about the file,
and so that Holos can add more facts about it later.

A pattern selects several files:

```cue
package holos

holos: spec: policy: settings: [=~"^projects/"]: data: owner: string
```

A rule that uses the path gives it an alias.  CUE changed the syntax.  Up to
language version v0.17 the alias stands in the brackets:

```cue
package holos

holos: spec: policy: settings: [PATH=string]: {
	path: PATH
	data: source: PATH
}
```

From language version v0.18 it stands after them, and the old form is an
error:

```cue
package holos

holos: spec: policy: settings: [string]~(PATH,_): {
	path: PATH
	data: source: PATH
}
```

The version is the `language: version` in `cue.mod/module.cue`.  A site with
v0.17 can use the new form in a file that starts with
`@experiment(aliasv2)`.

**A file whose content does not match its type.**  In a component with a
policy, a file of type `object` that is not a Kubernetes object stops the
render.  The error names the file and the task, and says to set
`artifact: type:` or to ask the author of the package.  An empty document is
skipped.  The other way round is allowed: a file of another type may hold a
Kubernetes object, and it gets no `object` rule.

The `Artifact` struct of [schema.md](schema.md) gets two fields:

```go
type Artifact struct {
	// ... Path, as today.

	// Type names what the file is, and is the first key of the policy that
	// selects it.  "object", a file of Kubernetes objects, when empty.
	Type string `json:"type,omitempty" yaml:"type,omitempty"`
	// Format is "json" or "yaml": how holos reads and writes the file.
	// Taken from the file extension when empty.  A file whose type is
	// "object" is YAML when its extension says nothing.
	Format string `json:"format,omitempty" yaml:"format,omitempty"`
}
```

### V2: Duplicate detection

**Decision: two objects with the same kind and name in one file stop the
render, also when they are equal.**

It happens when two outputs with the same object are joined.  Unification
alone would find two different copies and merge two equal ones without a
word.  An object that a task wrote twice is a mistake in either case.  The
error names the file, the two keys and both documents:

```
component vault: components/vault/vault.gen.yaml: apps/v1/Deployment vault/vault: document 4 duplicates document 1
```

This is part of the step that loads the objects, so it holds for a component
with a policy.

Two other checks exist today, and stay as they are:

- Two sinks cannot have the same final path, and no sink can write below the
  directory of another
  ([rendering.md step 2](rendering.md#step-2-collect-tasksets-and-merge-into-one-dag)).
- In a site with `cue.mod/holos.sum`, two components with the same output
  base directory cannot have the same object
  ([modules.md M8](modules.md#m8-signed-modules)).  This check runs after
  the policy, so that it sees the final content.

### V3: The policy of a TaskSet

<a id="v3-verification-policy"></a>

**Decision: the policy is `spec.policy` of the `TaskSet`.  Holos unifies it
with each final file after every task of every component has passed, and
before it writes the first artifact.  A platform says with `policyMode` which
components need a policy.**

Each component is its own CUE evaluation and gets only string tags from the
platform.  So the policy has to be part of the component's own value.  A site
sets it once, on the final `TaskSet` in the directory that renders its
components ([V6](#v6-unification-by-downstream-modules)).

```go
type TaskSetSpec struct {
	// ... Tasks and Disabled, as today.

	// Policy is unified with the final files of the component, by type.
	// It is open below the type.  Holos never decodes it, since a rule
	// such as >=3 is not a concrete value.
	Policy map[string]any `json:"policy,omitempty" yaml:"policy,omitempty"`
}
```

**No policy is skipped without a word.**

- **The shape is checked when the policy loads:** a type, then a kind, then
  a name, then a struct.  For another type it is the type, the path and a
  struct.  A rule one level too shallow, such as
  `object: ["v1/Secret"]: "Forbidden"`, stops the render.
- **An exact kind has to be `<apiVersion>/<kind>`.**  Otherwise the render
  stops with
  `Deployment is not <apiVersion>/<kind>, such as apps/v1/Deployment`.  The
  same holds for each kind of a disjunction, such as
  `["v1/Secret" | "Deployment"]`.
- **A key above the object has no `?` and no `!`.**  Such a key stops the
  render, since it says nothing that a key in brackets does not say.
- **An error or an incomplete value above the object stops the render,**
  such as a policy inside an `if` that CUE cannot decide.
- **An error in the body of a rule stops the render when the rule selects an
  object.**  CUE does not evaluate the body of a pattern before that.  So a
  misspelled reference in a rule that selects nothing is not reported as such.
- **An older API version is refused.**  A `v1alpha5` or `v1alpha6` component
  that sets a policy stops the render, since its loader ignores the field.

**When the policy runs.**

1. Every task of every selected component runs.  A failed task fails the
   render as in [rendering.md R8](rendering.md#r8-failure-semantics).
2. Holos holds each artifact in memory instead of writing it.
3. Holos unifies each held file with the policy of its component.  It
   collects the errors of all components and reports them together, sorted by
   component.
4. In a site with `cue.mod/holos.sum`, Holos compares the objects of the
   components ([V2](#v2-duplicate-detection)).
5. Holos writes the artifacts, prunes, and writes the manifest
   ([manifest.md F8](manifest.md#f8-the-order-of-writes)).  The digests in
   the manifest are those of the written bytes.  An entry names the task that
   made the file, also when the policy changed it after that.

So the policy is not a node of the DAG, and no task can depend on it.  Holos
holds the writes of every site with a v1beta1 platform, also of one without a
policy ([rendering.md R8](rendering.md#r8-failure-semantics)).

Three things follow:

- **A `Command` task that validates runs before the policy,** and does not
  see what the policy adds.
- **A task that depends on an `Artifact` task runs before the file is on
  disk.**  It has to read the artifact's input and not the write-to
  directory.
- **"Writes no artifact" is about the write-to directory.**  The first pull
  of a Helm chart fills the component's `vendor/` directory earlier, and what
  a broken render left behind is cleaned up earlier.  If the disk fails
  during step 5, some files are new and some are old, as today.

The policy is not part of the identity of a task, so tasks with `dedupe`
still share a run ([identity.md](identity.md)).

**`holos render component` applies the policy of a v1beta1 component too,**
and holds its writes in the same way, so both commands write the same
artifacts.  For a `v1alpha5` or `v1alpha6` component it stays as it is.

**A required policy.**  Each component of the platform has a `policyMode`:

```cue
package holos

holos: spec: components: [string]: policyMode:     *"Required" | "Optional"
holos: spec: components: "legacy-app": policyMode: "Optional"
```

The example starts with `holos:`.  Without it CUE makes a new field beside
the platform, and nothing is required.

- It is `"Required"` or `"Optional"`, and `"Optional"` when it is not set.
  Holos refuses any other string, and names its line.  There is no setting for the whole
  platform, since a pattern sets all components as above.
- **A required component without a rule stops the render** before any task
  runs, and the error names every such component with the line of its
  `policyMode`.  A policy without a rule, such as `{}` or `{...}`, does not
  count.
- **`"Optional"` allows a component to have no policy.**  It does not turn a
  policy off.
- **Holos refuses an unknown field in a component of the platform,** and a
  known one in another case, such as `PolicyMode`.  Otherwise a misspelled
  `policyMode` would require nothing.  Hidden fields and definitions are
  allowed.
- A `v1alpha5` or `v1alpha6` component has no policy, so a required one stops
  the render.  A disabled component is not checked.
- With `--selector` only the selected components are checked, and old files
  of the others stay as they are.  So CI renders the whole platform.
- `holos render component` does not read the platform, so it cannot say that
  a policy is missing, or that a name in one selects nothing.
- **Holos v0.110.0 is the first release that has `policyMode`.**  An older Holos ignores
  it.  A platform that unifies its components with the schema `core.#Platform`
  or `author.#Platform` needs the schema of that release in `cue.mod/gen` too.
  With an older one CUE stops the render with `policyMode: field not allowed`.

```go
type Component struct {
	// ... the fields of today.

	// PolicyMode is "Required" or "Optional".  "Optional" when empty.
	PolicyMode string `json:"policyMode,omitempty" yaml:"policyMode,omitempty"`
}
```

The published CUE schema is made from the Go types, so it gets the fields of
this chapter too.

**A rule that selects nothing.**  In one component that is normal.  In the
whole platform the name may be misspelled, so `holos render platform` says
so.  It is not an error, since a rule such as "no `v1/Secret`" is right when
it selects nothing:

| In the policy | When nothing in the platform fits |
| -- | -- |
| a type other than `object` that no file has, such as `setings` or `objects` | warning |
| an exact object or path, plain or in brackets | warning |
| exact kinds with only `[_]` or regular expressions below | one line at the info level that lists them |
| a regular expression or `[_]` | nothing |

```
policy: no file has the type setings (./policy.cue:5:2)
policy: no file of the type settings has the path projects/book.json (./policy.cue:6:13)
policy: no object apps/v1/Deployment kube-system/coredn (./policy.cue:8:29)
policy: no object of these kinds: v1/Secret, apps/v1/Deploymnt
```

- **A name counts once for the whole platform.**  It is used when it selects
  something in one component that has it in its policy.  An object in a component
  without that rule does not count, since the rule does nothing for it.
- **Each name of `["a" | "b"]` counts by itself.**  An exact object below two
  kinds is used when one of them has it.
- A path below a type that no file has gives no second warning, and a kind is not
  in the line when an object below it has a warning.
- The names of a disabled component do not count.
- With `--selector` Holos says nothing of this, since the rest of the platform is
  not known.  A render that a policy stops says nothing of it either.

A file of another type that holds a Kubernetes object, in a component with
`object` rules, gives a line at the info level too, also with `--selector`.  It is
allowed ([V1](#v1-key-formats)), but a misspelled `type: "Object"` looks the
same.

### V4: Loader mechanics

**Decision: Holos loads each object and each data file by itself, unifies it
with what the policy has for its keys, and looks only at that value.  A file
to which the policy adds nothing keeps its bytes.**

**Loading the policy.**

- The policy stays out of the check for concrete values and out of the decode
  of the `TaskSet`, since a rule such as `replicas: >=3` fails both.
- Holos keeps no evaluated component in memory for it.  A CUE value that is
  kept keeps the whole evaluated site: 910 MiB for 11 components in a trial,
  against 17 without.  So the policy is copied into a small context of its
  own.
- **The copy decides what passes, and the original decides what fails.**  CUE
  gives a copy no positions, and an error has to name the line of the site's
  file.  So when the copy refuses an object, Holos evaluates the component
  again, and unifies with the policy as the site has it.
- **Holos uses a copy only when it decides as the original does.**  Otherwise
  it evaluates the component again in every render, which about doubles the
  time to evaluate that component.  That happens when the policy goes through
  a definition, such as the `#Component` of a package, since CUE then marks it
  as closed ([V6](#v6-unification-by-downstream-modules)).  It also happens
  when the CUE files of the component and its packages have different language
  versions, such as v0.17 and v0.18, or use `@experiment`.

**For each file of type `object`:**

1. Read the file as a YAML stream or as JSON.
2. Split each object with `items` whose kind ends in `List`, such as `v1/List`
   or `v1/SecretList`, into its elements.  So no list hides an object from a
   rule.  A list in a list stops the render, and so does an object with
   `items` that has another kind or a `metadata.name`, since it could be an
   object and not a list.  An element of a list such as `v1/SecretList`
   that has no `apiVersion` and no `kind` gets those of the list, as `kubectl`
   gives it.  Holos writes them too when the policy adds something to the
   file.
3. Make the two keys ([V1](#v1-key-formats)), and stop at a duplicate
   ([V2](#v2-duplicate-detection)).  An object without `metadata.name`, such
   as one with `generateName`, stops the render.
4. Unify the object with what the policy has for its keys.  Holos does not
   look at the rest of the policy, so a rule in brackets for an object
   elsewhere does nothing.
5. Stop on a conflict, on a value that is not concrete, and when a part of
   the identity changed: the `apiVersion`, the kind, the namespace or the
   name.

`annotations: null` and `labels: null` in an object count as absent when the
policy adds one.  Otherwise a rule that adds a label would conflict with
them.

**For each data file** Holos fills in `path`, `format` and `data`, unifies
them with what the policy has for the type and the path, and stops at a
conflict and at a value that is not concrete.  A file that no rule selects cannot
stop the render.  `null` is a value in a data file, also for `metadata.labels`.

**Writing.**

- A file to which the policy adds nothing keeps its exact bytes.  Holos
  decides that by the data, and not by CUE's `Equals`, which also sees hidden
  fields and definitions.
- **Holos changes no value that the policy does not name.**  A changed file of
  objects is read and written with `sigs.k8s.io/yaml`, the library of `kubectl`.  The
  encoder of the `Resources` task damaged some strings in a trial.
- A string that the library cannot write so that it reads the same stops the
  render, such as one with a control character.
- As for `kubectl`, a block string at the end of a file without a final
  newline ends in a newline.
- A changed file of objects loses its comments, the order of its fields and its
  indentation.
- **A YAML data file has readers that disagree,** such as about an unquoted `on`,
  `010` or `1.20`.  So Holos adds to the file, at the end of a mapping or list, and
  keeps the text of every value, with its comment, tag and anchor.  The layout,
  such as the indentation, a blank line or a folded string, can look different.
  Then it reads the result again.  It stops the render when a value could read in
  another way, when the file has a directive such as `%YAML`, when the policy
  changes only one place of an anchor and its aliases, and when it adds to a
  value from a merge key.
- A policy sees a word such as `on` or `yes`, a date and each key of a YAML data
  file as the string that the file has.  A tagged value such as `!Ref x` is the
  value without the tag.
- A JSON file stays JSON, and a changed one is indented, with its fields sorted.
- A JSON data file with a field twice, or with a character that is not valid
  Unicode, stops the render when a rule selects it.  So does a YAML one with a key
  twice, also as `1` and `0x1`, or with a merge key that is not the first key of
  its mapping, since readers take different values.

**Errors.**  Each one has the component, the file, the object, the field, a
text, and the line of the policy.

- A missing value is named as such:
  `spec.replicas: is missing, and the policy needs >=3`.
- CUE's line `errors in empty disjunction` is left out.  When two rules give
  one field two defaults, the error names the lines of both.
- **For a Secret, Holos prints the path, the line and the text of an
  `error()`,** and never a message of CUE, which can hold the value.  Holos
  knows only that a `v1/Secret` is secret.  A data file that holds one, at any
  depth, counts as a Secret as a whole, but not one that has the text of a
  Secret in a string.  A rule on another kind can print a
  value of the file.  So can a rule that makes the name of a field from a
  value of the Secret, since the path has that name.

### V5: CLI surface

**Decision: `holos show resources` prints what a policy is unified with.**

The command runs the tasks, stops before the policy, and prints each
component: `object` by its two keys, and every other type by path with
`path`, `format` and `data`.  It has `--format` and the selectors of
`holos show buildplans`.  With it an author can try a rule with `cue vet` and
does not have to render each time:

```console
$ holos show resources >resources.yaml
$ holos cue vet -c -d '{[string]: _policy}' policy.cue resources.yaml
web.object."v1/Secret"."default/login".kind: use an ExternalSecret:
    ./policy.cue:4:28
```

- **The output is one struct with a field for each component,** by its key in the
  platform.  So `cue vet` names the component in each error, and one pattern
  gives the policy to all of them.  A disabled component is `{}`.
- **The command prints every value, those of a Secret too,** and its help says
  so.  `cue vet` prints them too when a rule conflicts with them.
- **It needs no policy,** and does not check `policyMode`.  A policy that refuses
  a file does not stop it.  A policy whose shape is wrong does, since the
  component does not load ([V3](#v3-the-policy-of-a-taskset)).
- **It writes nothing** to the write-to directory, and takes no lock there.  A
  chart that a component has not committed goes to a temporary directory and not to
  the component's `vendor/`.  The chart cache of the user is filled as in a render.
  A `Command` task can still write what it likes.
- **What stops a render with any policy stops this command,** such as a file of
  type `object` that is no Kubernetes object, or an object twice in one file.  It
  then prints the errors of all components and no resources.
- **An object in two files of one component** is allowed in a render, and has one
  place in the output.  So the command stops when the two differ.
- **A data file that Holos cannot read has no `data` in the output,** and Holos
  warns of it, since it stops a render only when a rule selects it.
- A `v1alpha5` or `v1alpha6` component has no policy, so it is left out with a
  warning.

`cue vet` says whether the rules pass.  It does not show what they add to a file,
which `holos render component` does.

`holos show buildplans` says that a component has a policy, and does not
print the rules.

### V6: Unification by downstream modules

**Decision: a policy is an ordinary CUE value.  A module exports rules as a
regular field, and never as a definition.  The site unifies the rules that
it wants, and sets the policy once, on the final `TaskSet`.  A package has no
field for it.**

A security team publishes a rule:

```cue
// example.com/security, policy.cue
package security

NoSecretData: object: ["v1/Secret"]: [_]: {
	data?: [string]:       error("no data in Git, use an ExternalSecret")
	stringData?: [string]: error("no data in Git, use an ExternalSecret")
}
```

The site unifies it with a rule of its own:

```cue
// policy.cue of the site
package holos

import "example.com/security"

_policy: security.NoSecretData & {
	object: ["apps/v1/Deployment"]: [_]: spec: replicas: *2 | >=2
}
```

**Why not a definition.**  A definition closes every struct that it names.
With `#NoSecretData` instead, CUE refuses each field of the object that the
rule does not name, such as `apiVersion`, and it refuses a second type beside
`object`:

```cue
package security

#NoSecretData: object: ["v1/Secret"]: [_]: {
	data?: [string]: error("no data in Git, use an ExternalSecret")
}
```

```
object."v1/Secret"."vault/vault".apiVersion: field not allowed
```

**How a site sets the policy.**  Once, in the directory that renders every
component:

```cue
// component/component.cue of the site
package holos

holos: _components[_name]
holos: spec: policy: _policy
```

`_components` has the `TaskSet` of each component by its name, and `_name` is
the tag `holos_component_name`.  This works for a component of a package, for
each component of a meta-package and for a `TaskSet` of the site's own.

- **A package has no field `policy`.**  Such a field comes from a definition,
  so CUE marks the policy as closed, and Holos evaluates each component a
  second time ([V4](#v4-loader-mechanics)).
- **A package leaves `spec` of its `TaskSet` open,** with `spec: {...}`.
  Otherwise CUE refuses the policy with `field not allowed`.  Holos still
  refuses a misspelled field of `spec`.
- **`policyMode: "Required"` stops the render when the line is missing**
  ([V3](#v3-the-policy-of-a-taskset)).
- **A package adds no rule of its own at first,** since a site could not take
  it away.

## The fields of a package, by stage

`constraints` and `policy` have the same keys and different jobs:

| Stage | Field | Intent | Can it change a value that the package set? |
| -- | -- | -- | -- |
| 1 | `config` | set what the package offers as a parameter | yes, through the parameter |
| 2 | `constraints` | add to or check chosen objects before anything else changes them | no, a conflict stops the render |
| 3 | `annotations` | fill in a default for the component where neither the object nor its constraint has one | no |
| 4 | `patches` | override what the package made, with Kustomize | yes |
| 5 | the caller's steps, with `artifactProducer: "Caller"` | any other step on the sliced files | yes |
| 6 | `holos: spec: policy`, on the final `TaskSet` | have the last word on every final file, whatever made it | no, a conflict stops the render |

A `Command` task that validates runs before stage 6, and does not see what
the policy adds.

Use `policy` for what must be true of the committed file.  Use `constraints`
to give one object its own value before `annotations` and the patches.  A
sync wave is one: the package puts the wave of the component on each object
that has none, so a policy with another wave would conflict.

## How to write a policy

**Always use brackets,** also for an exact name.  A key in brackets is a CUE
pattern, which makes no field of its own.  A plain key makes one in every
component.  CUE evaluates it there, and with a rule such as `>=3`, which has
no concrete value, `cue export` of the component fails:

```cue
package holos

// Good.  cue export passes.
_good: ["apps/v1/Deployment"]: ["kube-system/coredns"]: spec: replicas: >=3

// Works in Holos, but cue export of the component fails.
_plain: "apps/v1/Deployment": "kube-system/coredns": spec: replicas: >=3
```

A plain key with an `error()` below it stops the render of every component,
also of one that has no such object.

**Use `error()` to forbid something.**  It is the one form for it.  The error
has the field, the text and the line of the policy.  It needs `language:
version` v0.14.0 or later in `cue.mod/module.cue`:

```cue
package holos

_policy: object: ["v1/Secret"]: [_]: kind: error("use an ExternalSecret")
```

A string that conflicts, such as `data?: [string]: "Forbidden"`, stops the
render too.  But CUE's message has both values then, the one from the file
too.  Holos leaves that message out only for a Secret
([V4](#v4-loader-mechanics)), and `cue vet` for none.

**Use `field?:` to check a field that may be absent, and `field:` to add
it.**

```cue
package holos

_policy: object: ["apps/v1/Deployment"]: [_]: {
	// Checked only where the object has it.  An object without spec gets
	// an empty one; spec?: does not add it.
	spec: paused?: false
	// Added where the object has none.
	metadata: labels: team: *"platform" | string
}
```

**Give a field one default.**  Two rules with two defaults for the same field
leave it without a value, and the render stops.  A narrower rule sets a fixed
value instead:

```cue
package holos

_policy: object: ["apps/v1/Deployment"]: {
	[_]: spec: replicas:                     *2 | >=2
	["kube-system/coredns"]: spec: replicas: 3
}
```

**Use `...` in a rule for a list.**  `containers: [{...}]` fits only a list
with one container.  This rule is for every container:

```cue
package holos

_pinned: [...{image: =~"@sha256:[0-9a-f]{64}$" | error("pin the image by digest"), ...}]

_policy: object: [=~"^apps/v1/(Deployment|DaemonSet|StatefulSet)$"]: [_]: spec: template: spec: {
	containers:      _pinned
	initContainers?: _pinned
}
```

**Leave out a component with `if`, and an object with `!=`.**

```cue
package holos

// Every component but one gets the policy.
if _name != "legacy-app" {
	holos: spec: policy: _policy
}

_policy: {
	// Every Deployment but one.
	object: ["apps/v1/Deployment"]: [!="kube-system/coredns"]: spec: replicas: >=2
}
```

**The order for a site that starts:**

1. Raise Holos to a version that has the policy.
2. Raise the shared module and the packages.
3. Render, and see no difference.
4. Add one rule, render, and read the difference.
5. Set `policyMode: "Required"` last.

## Worked example: no Secret in Git

A site forbids every Secret:

```cue
package holos

_policy: object: {
	["v1/Secret"]: [_]: kind: error("use an ExternalSecret")
	["apps/v1/Deployment"]: [_]: spec: replicas: *2 | >=2
}

holos: spec: policy: _policy
```

The component `vault` renders a chart.  Its final file has two objects:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: vault
  namespace: vault
spec:
  paused: false
---
apiVersion: v1
kind: Secret
metadata:
  name: vault-unseal
  namespace: vault
data:
  key: ZXhhbXBsZQ==
```

The Deployment has no replicas, so the policy adds `replicas: 2`.  The Secret
conflicts with the policy.  So the render fails and writes no artifact, and
the file on disk keeps its old content.  This is the error:

```
the policy stops the render, so no artifact was written:
component vault: components/vault/vault.gen.yaml: v1/Secret vault/vault-unseal: kind: use an ExternalSecret:
    ./policy.cue:4:28
```

The value of the Secret is not in it.  After the chart is changed to write no
Secret, the render passes, and the file has the Deployment with
`replicas: 2`.

## What a site can rely on

- **Holos changes a file only by unification with the policy.**  A value that
  the policy does not name stays as it is.
- **Each artifact that a successful `holos render platform` wrote satisfies
  the policy of its component.**  A render that fails writes no artifact.
- **The first keys stay.**  `object` with the two keys of
  [V1](#v1-key-formats), and `path`, `format` and `data` for any other type.
  Later versions may add a field beside `data`.
- **An older Holos refuses a `TaskSet` with `spec.policy`,** so it never
  renders without the policy.  It ignores `policyMode`.  A site without a
  policy needs no newer Holos, since a package sets no `spec.policy`.
