---
title: Policy
description: Have the last word on every rendered file.
weight: 65
---
<!-- cspell:ignore raedy tasksetspec -->

## Overview

A policy is a CUE value that Holos unifies with each file after every task has
run and before it writes the first one.  So a site has the last word on what it
commits, whatever made the file: CUE, a Helm chart, a patch or a command.  A
policy can add a field, give a default and check a value.  When a file conflicts
with it, the render stops and writes nothing.

This tutorial makes a small site with two components, adds a policy, and then
breaks each rule to show what Holos says.  It needs no cluster and no Helm chart.

The [Validators]({{< relref "validators.md" >}}) tutorial shows another way to
check a manifest.  A validator is a task that each component runs, and it runs
before the policy.  It can run any command, and it cannot add a field.

## The Code

### Holos Version

A policy needs Holos v0.110.0 or later.  This document was tested with the
following version.

{{< readfile file="_policy/script-01-holos-version/command.sh" code="true" lang="bash" >}}

{{< readfile file="_policy/script-01-holos-version/output.txt" code="true" lang="text" >}}

You also need `git` and `kubectl`, which Holos runs for the patch.

### Creating the Site

Create a platform in a new directory.

{{< readfile file="_policy/script-02-policy/init.sh" code="true" lang="bash" >}}

This tutorial uses `error()`, which CUE has from language version v0.14.0.  Raise
the version of the new platform.

{{< readfile file="_policy/script-02-policy/language.sh" code="true" lang="bash" >}}

Each component needs the two files that say which API version it uses.  The
[Hello Holos]({{< relref "hello-holos.md" >}}) tutorial explains them.

{{< readfile file="_policy/script-02-policy/typemeta.sh" code="true" lang="bash" >}}

The component `web` has two Deployments, `web` without a number of replicas and
`worker` with 5, and a patch.

{{< readfile file="_policy/script-02-policy/web.sh" code="true" lang="bash" >}}

The component `books` writes a data file, the settings of a tool.  The `type` of
its `Artifact` task says that the file is not a Kubernetes object.  The name
`settings` is one that you choose.

{{< readfile file="_policy/script-02-policy/books.sh" code="true" lang="bash" >}}

Add both components to the platform.

{{< readfile file="_policy/script-02-policy/platform.sh" code="true" lang="bash" >}}

Render the platform, and commit the files.  If you have not set your name and
email for git yet, run `git config --global user.name` and
`git config --global user.email` first.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{< readfile file="_policy/script-02-policy/commit.sh" code="true" lang="bash" >}}

### Adding a Policy

This policy has three rules:

1. Each Deployment gets the label `team`, unless it has one.
2. Each Deployment has 3 replicas or more, and 3 when it does not say.
3. The file `projects/books.json` has an owner.

The first key is the type of the file.  Below `object` come the kind and the name
of the object, and below any other type the path of the file.  Write both keys in
brackets.  A key in brackets selects what is there and makes no field.

{{< readfile file="_policy/script-02-policy/policy.sh" code="true" lang="bash" >}}

Each component has its own `policy.cue`, which takes the policy of the site.
Render the platform.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-policy.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-policy.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Look at the difference.  Kustomize indents some lists in another way than Holos
writes a changed file, so leave out the changes of spaces.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/diff-policy.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/diff-policy.txt" code="true" lang="diff" >}}

{{% /tab %}}
{{< /tabpane >}}

Both Deployments have the label.  `web` has 3 replicas now, and `worker` keeps its
5.  The policy only checks `projects/books.json`, so that file keeps its bytes.
The manifest has the new checksum of the file that changed.

Commit the policy.

{{< readfile file="_policy/script-02-policy/commit-policy.sh" code="true" lang="bash" >}}

### A Patch that Conflicts

Let the patch set 2 replicas.

{{< readfile file="_policy/script-02-policy/patch.sh" code="true" lang="bash" >}}

The render stops.  The error names the component, the file, the object, the field
and the line of the policy.  There are two errors, since 2 is neither the default
nor 3 or more.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-patch.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-patch.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

`holos render component` applies the policy too, and stops with the same errors.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/component-patch.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/component-patch.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Only the patch has changed, and nothing in `deploy`.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/status-patch.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/status-patch.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Put the patch back.

{{< readfile file="_policy/script-02-policy/undo-patch.sh" code="true" lang="bash" >}}

### Forbidding a Secret

Add a Secret to the component `web`, and a rule that forbids every Secret.
`error()` gives the text that a person reads.

{{< readfile file="_policy/script-02-policy/secret.sh" code="true" lang="bash" >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-secret.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-secret.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/component-secret.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/component-secret.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

The value of the Secret is in no output, also not in the debug log.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/grep-secret.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/grep-secret.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

A rule has to be a struct, since it is unified with a whole object.  This one is a
string.

{{< readfile file="_policy/script-02-policy/secret-shape.sh" code="true" lang="bash" >}}

It stops the render because of its shape, before a task runs.  So the value is not
in the output either.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-secret-shape.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-secret-shape.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/component-secret-shape.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/component-secret-shape.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Remove the rule, and keep the Secret for the next step.

{{< readfile file="_policy/script-02-policy/undo-rule.sh" code="true" lang="bash" >}}

### Trying a Rule

`holos show resources` prints what the policy is unified with, for each
component.  So you can look up the keys, and try a rule without a render each time.
It needs a Holos version after v0.110.0.  It runs the tasks, stops before the
policy, and writes nothing in the site.

It prints every value, those of a Secret too, so take care where you save the
output.  Save it outside the site.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/show-resources.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/show-resources.txt" code="true" lang="yaml" >}}

{{% /tab %}}
{{< /tabpane >}}

Write a rule, and check the saved output with `holos cue vet`.  The pattern `[string]`
gives the policy to every component.

{{< readfile file="_policy/script-02-policy/try-rule.sh" code="true" lang="bash" >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/vet-rule.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/vet-rule.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

The error names the component, the object and the line of the rule.  Change the
rule and run the command again until it says what you want.  It prints the values
that conflict, those of a Secret too, where `holos render` leaves them out.

Remove the Secret, the rule and the saved output.

{{< readfile file="_policy/script-02-policy/undo-secret.sh" code="true" lang="bash" >}}

### A Missing Value

Remove the owner from the data file.

{{< readfile file="_policy/script-02-policy/owner.sh" code="true" lang="bash" >}}

The policy says that there is an owner, and not who it is.  So Holos cannot
complete the file.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-owner.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-owner.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/component-owner.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/component-owner.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Put the owner back.

{{< readfile file="_policy/script-02-policy/undo-owner.sh" code="true" lang="bash" >}}

### Requiring a Policy

A component without a policy renders as it did before.  With `policyMode` the
platform requires one.  Set it for all components, and take the policy from
`books`.

{{< readfile file="_policy/script-02-policy/required.sh" code="true" lang="bash" >}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-required.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-required.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Set it to `"Optional"` for `books`, which allows that component to have no policy.

{{< readfile file="_policy/script-02-policy/optional.sh" code="true" lang="bash" >}}

The platform renders.  It gives a warning, since no component with a policy has a
file of the type `settings` now.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-optional.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-optional.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

`holos render component` does not read the platform, so it cannot say that a
policy is missing.

Undo the change.

{{< readfile file="_policy/script-02-policy/undo-required.sh" code="true" lang="bash" >}}

### Misspelled Names

A rule for a name that is not there does nothing, and that is right for a rule
that forbids something.  It can be a mistake too.  This policy misspells the name
of an object, a kind and a type.

{{< readfile file="_policy/script-02-policy/names.sh" code="true" lang="bash" >}}

The platform renders, and Holos lists each name that selects nothing.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-names.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-names.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Remove the file.

{{< readfile file="_policy/script-02-policy/undo-names.sh" code="true" lang="bash" >}}

### A Misspelled Reference

This rule refers to `_limits.raedy` in place of `_limits.ready`.

{{< readfile file="_policy/script-02-policy/reference.sh" code="true" lang="bash" >}}

A rule that CUE cannot decide stops the render, so no mistake turns a rule off.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/render-reference.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/render-reference.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Remove the file.

{{< readfile file="_policy/script-02-policy/undo-reference.sh" code="true" lang="bash" >}}

### Rendering One Component

`holos render component` writes the same files as `holos render platform`, and no
manifest.  Remove `deploy`, and render each component.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_policy/script-02-policy/component.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_policy/script-02-policy/component.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Git shows only that the manifest and its checksum are gone.  Put them back.

{{< readfile file="_policy/script-02-policy/undo-component.sh" code="true" lang="bash" >}}

## Next Steps

- `holos render platform --help` has a summary of the policy, and
  `holos show resources --help` says what it prints.
- The [core API]({{< relref "../api/core.md#type-tasksetspec" >}}) has the fields
  `policy` and `policyMode`, and the `type` and `format` of an artifact.
- [Resources: The Policy on the Final Files](https://github.com/holos-run/holos/blob/main/doc/design/v1beta1/resources.md)
  has each rule, how to write a rule for a list, and how to leave out a component.
