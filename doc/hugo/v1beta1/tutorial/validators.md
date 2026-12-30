---
title: Validators
description: Validate rendered manifests against policy definitions.
weight: 60
---
## Overview

Sometimes Helm charts render Secrets we do not want committed to version control
for security.  Helm charts often render incorrect manifests, even if they're
accepted by the api server.  For example, passing `null` to collection fields.
We'll solve both of these issues using a validate task to block manifests with a
Secret resource, and to verify the manifest against Kubernetes type definitions.

1. If a Helm chart renders a Secret, Holos errors before writing the manifest
and suggests an ExternalSecret instead.
2. Each resource is validated against a field named by the value of the kind
field.  For example, a `kind: Secret` resource validates against `secret: {}` in
CUE.  `kind: Deployment` validates against `deployment: {}` in CUE.
3. The final manifest is validated, covering the output of every task that
produced it.

A validator is a task of kind `Command` that takes the rendered manifest as an
input.  The task that writes the manifest depends on the validate task, so
nothing is written unless the manifest passes.  The diagram shows the tasks of
the podinfo component.  An arrow means the task on the right uses the output of
the task on the left.

```mermaid
---
title: Tasks of the podinfo TaskSet
---
graph LR
    helm[helm]
    resources[resources]
    kustomize[kustomize]
    validate[validate]
    deploy[deploy<br/>writes the file]

    helm --> kustomize
    resources --> kustomize
    kustomize --> validate --> deploy
    kustomize --> deploy
```

## The Code

### Holos Version

Ensure you have a current version of `holos` installed.  This document was
tested with the following version.

{{< readfile file="_validators/script-01-holos-version/command.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-01-holos-version/output.txt" code="true" lang="text" >}}

### Generating the Structure

Use `holos` to generate a minimal platform directory structure. First, create
and navigate into a blank directory. Then, use the `holos init platform v1beta1`
command to generate a minimal platform.

{{< readfile file="_validators/script-02-validators/mkdir-and-init.sh" code="true" lang="bash" >}}

Make an initial commit to track changes.  Git needs to know who you are to
commit, so if you have not set your name and email yet, run `git config --global
user.name` and `git config --global user.email` first.  The commands use
`git init -b main` so the branch is named `main` whatever your git default is.
The commit hashes in the output on this page will differ from yours.  If your
git signs commits and prompts for a key, add `-c commit.gpgsign=false` after
`git` in the commit commands, or sign them as usual.

{{< readfile file="_validators/script-02-validators/git-init.sh" code="true" lang="bash" >}}

### Creating the Component

Create the directory for the `podinfo` component.

{{< readfile file="_validators/script-02-validators/mkdir-component.sh" code="true" lang="bash" >}}

Each v1beta1 component needs two small files that say which API version it
uses, `typemeta.yaml` and `typemeta.cue`.  The [Hello Holos]({{< relref "hello-holos.md" >}}) tutorial explains them.  Write them for the `podinfo`
component:

{{< readfile file="_validators/script-02-validators/typemeta-yaml-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/typemeta-yaml-body.yaml" code="true" lang="yaml" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/typemeta-cue-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/typemeta-cue-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

Then add the CUE configuration of the Helm chart to the component.

{{< readfile file="_validators/script-02-validators/podinfo-component-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/podinfo-component-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

Register the component with the platform.  The key `podinfo` under
`platform: components` is the key of the component.

{{< readfile file="_validators/script-02-validators/register-podinfo-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/register-podinfo-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

Render the platform.  Holos prints how long each step took at the end of its
lines, and the output on this page leaves the times out.  The render also writes
`deploy/holos.manifest.json` and its checksum, which list the rendered
components.  See the [upgrade guide]({{< relref "../upgrade.md" >}})
for the manifest.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/render-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Add and commit the initial configuration.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/git-commit-initial.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/git-commit-initial-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

### Define the Valid Schema

We'll use a CUE package named `policy` so the entire platform configuration in
package `holos` isn't loaded every time we validate a manifest.

Create `policy/validation-schema.cue` with the following content.

{{< readfile file="_validators/script-02-validators/mkdir-policy.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/policy-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/policy-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

### Configuring the Validate Task

Add a `validate` task to the `Tasks` field of the [ComponentConfig]({{< relref "../api/author.md#type-componentconfig" >}})
to validate the rendered manifest of every component.  Each entry of `Tasks` is
unified into the `spec.tasks` field of the component's [TaskSet]({{< relref "../api/core.md#type-taskset" >}}).

{{< readfile file="_validators/script-02-validators/validators-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/validators-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

Three parts of this file matter.

1. The `validate` task has kind `Command` and lists the manifest,
   `podinfo.gen.yaml`, as its input.  Holos runs the task only after the task
   that writes its input has finished.
2. `holos.buildContext.holosExecutable` is the path of the `holos` that is
   running the render, so the task validates with the same version of `holos`.
   `holos.buildContext.tempDir` is the temporary directory Holos writes the
   task inputs to, so the last argument names the copy of the manifest to
   validate.
3. `deploy: dependsOn: validate: {}` makes the `deploy` task, which writes the
   manifest under `deploy/`, wait for the `validate` task.  If validation fails,
   Holos never writes the file, so a failed render leaves `deploy/` as it was.

The file is at the root of the platform, so it applies to every component, like
a mix-in.

### Patching Errors

Render the platform to see validation fail.  The podinfo chart has no Secret,
but it produces an invalid Deployment because it sets the container resource
limits field to `null`.  The output on this page leaves out how long each step
took.  The line that names the temporary copy of the manifest, `holos.render/podinfo.gen.yaml`,
names a temporary directory, so its number of `../` and its digits differ on
your machine, and it can be in another place in the list.  Holos exits with an error, and does not write
`deploy/components/podinfo/podinfo.gen.yaml`.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/render-fail-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

We'll use a Kustomize patch to replace the `null` limits field with a valid
equivalent value.

{{% alert title="Important" color="primary" %}}
This configuration is defined in CUE, not YAML, even though we're configuring a
Kustomize patch.  CUE gives us access to the unified platform configuration.
{{% /alert %}}

{{< readfile file="_validators/script-02-validators/patch-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/patch-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

Now the platform renders.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/render-pass-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

## Inspecting the TaskSet

The TaskSet patches the output of the upstream helm chart without modifying it,
then validates the manifest against the Kubernetes type definitions before the
`deploy` task writes it.  Print it with `holos show buildplans`.  The `sed`
leaves out the `buildContext`, which holds paths on your machine.  The first
argument of the `validate` task is the path of the `holos` executable on your
machine, and the output on this page shows `holos`.  The `${TMPDIR_PLACEHOLDER}`
stands for the temporary directory, which Holos fills in while it renders.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/show-buildplans.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/taskset-output.yaml" code="true" lang="yaml" >}}

{{% /tab %}}
{{< /tabpane >}}

Compare the tasks with the diagram at the top of the page.  The `deploy` task
lists `validate` in its `dependsOn` field, and the `validate` task takes
`podinfo.gen.yaml`, the output of the `kustomize` task, as its input.

## Catching Mistakes

Suppose a teammate downloads a helm chart that includes a Secret unbeknown to
them.  Holos catches the problem and suggests an ExternalSecret instead.

Mix in a Secret to see what happens.

{{< readfile file="_validators/script-02-validators/secret-header.sh" code="true" lang="bash" >}}

{{< readfile file="_validators/script-02-validators/secret-body.cue" code="true" lang="cue" highlight="linenos=inline" >}}

{{< readfile file="_validators/script-02-validators/eof-trailer.sh" code="true" lang="bash" >}}

Render the platform to see the error.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/render.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/secret-fail-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

{{% alert title="Important" color="primary" %}}
Holos returns an error if the rendered manifest has a Secret.
{{% /alert %}}

The `deploy` task did not run, so the file under `deploy/` is the one from the
last good render.  Count the Secrets in it.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/grep-secret.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/grep-secret-output.txt" code="true" lang="text" >}}

{{% /tab %}}
{{< /tabpane >}}

Remove the secret to resolve the issue.

{{< readfile file="_validators/script-02-validators/rm-secret.sh" code="true" lang="bash" >}}

## Inspecting the diff

The validation and patch results in a correct Deployment, verified against the
Kubernetes type definitions.  The diff shows only the rendered component, not
the changed `deploy/holos.manifest.json`.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

{{< readfile file="_validators/script-02-validators/git-diff.sh" code="true" lang="bash" >}}

{{% /tab %}}
{{% tab header="Output" %}}

{{< readfile file="_validators/script-02-validators/git.diff" code="true" lang="diff" >}}

{{% /tab %}}
{{< /tabpane >}}

## Next Steps

You have now seen each kind of task that a component uses: Helm, Resources,
Kustomize, and Command.  To read more about the tasks and the fields of a
component, see the [ComponentConfig]({{< relref "../api/author.md#type-componentconfig" >}})
and [TaskSet]({{< relref "../api/core.md#type-taskset" >}}) reference.

The [Policy]({{< relref "policy.md" >}}) tutorial comes next.  A policy is unified
with every file of a component, and can add a field as well as check one.

