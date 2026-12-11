---
title: CUE
description: Render component manifests directly from CUE.
weight: 50
---
## Overview

This tutorial demonstrates how to add additional resources to a component using
CUE. Holos components often mix in resources, eliminating the need to modify
existing charts or manifests. In this tutorial, we'll add an [ExternalSecret]
resource to the podinfo Helm chart configured in the [Hello Holos] tutorial.

Key concepts:

1. Resources are validated against `#Resources` defined at the root.
2. Custom Resource Definitions are imported into CUE schemas.
3. Helm, Kustomize, and CUE can be mixed together within the same component.

## The Code

### Holos Version

Ensure you have a current version of `holos` installed.  This document was
tested with the following version.

{{< readfile file="_cue/script-01-holos-version/command.sh" code="true" lang="bash" >}}

{{< readfile file="_cue/script-01-holos-version/output.txt" code="true" lang="text" >}}

### Generating the Structure

Use `holos` to generate a minimal platform directory structure. First, create
and navigate into a blank directory. Then, use the `holos init platform v1beta1`
command to generate a minimal platform.

{{< readfile file="_cue/script-02-cue/mkdir-and-init.sh" code="true" lang="bash" >}}

Make an initial commit to track changes.  Git needs to know who you are to
commit, so if you have not set your name and email yet, run `git config --global
user.name` and `git config --global user.email` first.  The commands use
`git init -b main` so the branch is named `main` whatever your git default is.
The commit hashes in the output on this page will differ from yours.  If your
git signs commits and prompts for a key, add `-c commit.gpgsign=false` after
`git` in the commit commands, or sign them as usual.

{{< readfile file="_cue/script-02-cue/git-init.sh" code="true" lang="bash" >}}

### Creating the Component

Create the directory for the `podinfo` component.

{{< readfile file="_cue/script-02-cue/mkdir-component.sh" code="true" lang="bash" >}}

Each v1beta1 component needs two small files that say which API version it
uses, `typemeta.yaml` and `typemeta.cue`.  The [Hello Holos]({{< relref "hello-holos.md" >}}) tutorial explains them.  Write them for the `podinfo`
component:

{{< readfile file="_cue/script-02-cue/typemeta-yaml-header.sh" code="true" lang="bash" >}}

{{< readfile file="_cue/script-02-cue/typemeta-yaml-body.yaml" code="true" lang="yaml" >}}

{{< readfile file="_cue/script-02-cue/eof-trailer.sh" code="true" lang="bash" >}}

{{< readfile file="_cue/script-02-cue/typemeta-cue-header.sh" code="true" lang="bash" >}}

{{< readfile file="_cue/script-02-cue/typemeta-cue-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_cue/script-02-cue/eof-trailer.sh" code="true" lang="bash" >}}

Then add the CUE configuration of the Helm chart to the component.

{{< readfile file="_cue/script-02-cue/podinfo-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_cue/script-02-cue/podinfo-component-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_cue/script-02-cue/eof-trailer.sh" code="true" lang="bash" >}}

Register the component with the platform.  The key `podinfo` under
`platform: components` is the key of the component.

{{< readfile file="_cue/script-02-cue/register-podinfo-header.sh" code="true" lang="bash" >}}

{{< readfile file="_cue/script-02-cue/register-podinfo-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_cue/script-02-cue/eof-trailer.sh" code="true" lang="bash" >}}

Render the platform.  Holos prints how long each step took at the end of its
lines, and the output on this page leaves the times out.  The render also writes
`deploy/holos.manifest.json` and its checksum, which list the rendered
components.  See the [upgrade guide]({{< relref "../upgrade.md" >}})
for the manifest.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/render-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Add and commit the initial configuration.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/git-commit-initial.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/git-commit-initial-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

### Mixing in Resources

We use the `Resources` field of the component to mix in resources to any
component kind.  This field is a convenient wrapper around a task of the
[TaskSet]({{< relref "../api/core.md#type-taskset" >}}) that writes
the resources to a file, so a Helm, Kustomize or CUE component can all use it.

Create the `mixins.cue` file.

{{< readfile file="_cue/script-02-cue/mixins-header.sh" code="true" lang="bash" >}}

{{< readfile file="_cue/script-02-cue/mixins-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_cue/script-02-cue/eof-trailer.sh" code="true" lang="bash" >}}

{{% alert title="Important" color="primary" %}}
Holos uses CUE to validate mixed in resources against a schema.  The `Resources`
field validates against the `#Resources` definition in `resources.cue` at the
root of the platform.
{{% /alert %}}

### Importing CRDs

The platform directory that `holos init platform v1beta1` made holds these files
and directories.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/ls-platform.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/ls-platform-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

`resources.cue` defines `#Resources`, which maps each resource kind you may mix
in to its schema.  `cue.mod` holds the schemas themselves.  Holos includes CUE
schema definitions for many Custom Resource Definitions (CRDs), including the
ExternalSecret.  They are in `cue.mod/gen`.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/ls-gen.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/ls-gen-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

The `types_gen.cue` file in that directory defines `#ExternalSecret`.
`resources.cue` imports it and adds the kind to `#Resources`:

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/grep-resources.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/grep-resources-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

The platform already ships the ExternalSecret schema in `cue.mod/gen`, so you do
not need to import it.  Timoni generated that file.  To show how such a file is
made, the commands below import the same CRD with `cue` into a `crd-import`
directory, so the platform does not change.  They fetch the CRD bundle of
external-secrets, pick the ExternalSecret CRD out of it with `awk`, export the
schema of its `v1beta1` version as JSON, and import the JSON schema as the
`#ExternalSecret` definition.  The output is the start of the CUE file that
`cue import` wrote.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/import-crd.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/import-crd-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{% alert title="Tip" color="success" %}}
Take a look at
`cue.mod/gen/external-secrets.io/externalsecret/v1beta1/types_gen.cue` to see
the imported definitions that the platform ships.
{{% /alert %}}

To add a CRD the platform does not ship, put the imported file under
`cue.mod/gen/<group>/<kind>/<version>/`, and set `apiVersion` and `kind` in it
as the shipped files do.  Plain `cue import` leaves them as optional strings, so
a resource would render without its `apiVersion`.  The shipped file sets them to
constants:

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/grep-shipped.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/grep-shipped-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Then add the resource kind to the `#Resources` struct, as `resources.cue` does
for the ExternalSecret.  Typically, this is done by creating a new file that CUE
unifies with the existing `resources.cue` file, or by editing `resources.cue`
itself.

## Reviewing Changes

Render the platform with the `ExternalSecret` mixed into the podinfo component.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/mixin-render-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Take a look at the diff to see the mixed in `ExternalSecret`.  The diff shows
only the rendered component, not the changed `deploy/holos.manifest.json`.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_cue/script-02-cue/git-diff.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_cue/script-02-cue/git.diff" code="true" lang="diff" >}}

{{% /tab %}}
{{< /tabpane >}}

We saw how to mix in resources using the `Resources` field of the component.
This approach works for every kind of component in Holos, allowing seamless
integration without needing to fork the upstream Helm chart.  This way, we can
easily update to new podinfo versions as they're released.

## Next Steps

This tutorial uses the `#Resources` structure to map resource kinds to their
schema definitions in CUE. This structure is defined in `resources.cue` at the
root of the platform. Open `resources.cue` to see this mapping structure.

The [Validators]({{< relref "validators.md" >}}) tutorial comes next.  It validates the rendered manifests against a policy.

[ExternalSecret]: https://external-secrets.io/latest/api/externalsecret/
[Hello Holos]: {{< relref "./hello-holos.md" >}}
