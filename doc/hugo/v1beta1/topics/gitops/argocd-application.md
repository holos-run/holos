---
title: ArgoCD Application
description: Configuring an Application for each Component.
weight: 110
---
## Overview

This topic covers how to mix in an ArgoCD Application to all components.  We'll
use the `Tasks` field of [ComponentConfig] defined by the author schema.  Each
task you add to `Tasks` joins the [TaskSet] of every component.

## The Code

### Generating the structure

Use `holos` to generate a minimal platform directory structure.  Start by
creating a blank directory to hold the platform configuration.

```shell
mkdir holos-argocd-application && cd holos-argocd-application
```

```shell
holos init platform v1beta1
```

### Creating an example Component

Create a directory for the example `podinfo` component we'll use to render
platform manifests.

```bash
mkdir -p components/podinfo
```

Tell holos the component is a TaskSet.  `typemeta.yaml` names the version and
the kind, and `typemeta.cue` embeds it into the `holos` field.  The
[Hello Holos]({{< relref "../../tutorial/hello-holos.md" >}}) tutorial explains
both files.

```bash
cat <<EOF >components/podinfo/typemeta.yaml
```
```yaml
apiVersion: v1beta1
kind: TaskSet
```
```bash
EOF
```
```bash
cat <<EOF >components/podinfo/typemeta.cue
```
```cue {linenos=inline}
@extern(embed)
package holos

import "encoding/json"

holos: _ @embed(file=typemeta.yaml)

holos: {
	_buildContext: string | *"{}" @tag(holos_build_context, type=string)
	buildContext: json.Unmarshal(_buildContext)
}
```
```bash
EOF
```

Create the CUE configuration for the example `podinfo` component.

```bash
cat <<EOF >components/podinfo/podinfo.cue
```
```cue {linenos=inline}
package holos

holos: Component.TaskSet

Component: #Helm & {
	Name: "podinfo"
	Chart: {
		version: "6.6.2"
		repository: {
			name: "podinfo"
			url:  "https://stefanprodan.github.io/podinfo"
		}
	}
	Values: ui: {
		message: string | *"Hello World" @tag(message, type=string)
	}
}
```
```bash
EOF
```
Integrate the `podinfo` component into the platform.

```bash
cat <<EOF >platform/podinfo.cue
```
```cue {linenos=inline}
package holos

platform: components: podinfo: {
	name: "podinfo"
	path: "components/podinfo"
}
```
```bash
EOF
```

## Adding ArgoCD Application

Configure Holos to render an ArgoCD Application by adding two [Task] values to every
TaskSet holos produces.  The first task uses the `Resources` kind to write the
resource to a file in the artifact store.  The second uses the `Artifact` kind
to write that file to the deploy directory.  We're unifying our custom
configuration with the existing `#ComponentConfig` defined in `schema.cue`.

```bash
cat <<EOF >argocd-application.cue
```
```cue {linenos=inline}
package holos

import (
	"path"
	app "argoproj.io/application/v1alpha1"
)

#ComponentConfig: {
	Name:          _
	OutputBaseDir: _

	let ArtifactPath = path.Join([OutputBaseDir, "gitops", "\(Name).application.gen.yaml"], path.Unix)
	let ResourcesPath = path.Join(["deploy", OutputBaseDir, "components", Name], path.Unix)

	Tasks: {
		"application": {
			kind:   "Resources"
			output: "\(Name).application.yaml"
			resources: Application: (Name): app.#Application & {
				metadata: name:      Name
				metadata: namespace: "argocd"
				spec: {
					destination: server: "https://kubernetes.default.svc"
					project: "default"
					source: {
						path:           ResourcesPath
						repoURL:        "https://example.com/example.git"
						targetRevision: "main"
					}
				}
			}
		}
		"application-artifact": {
			kind:   "Artifact"
			inputs: ["\(Name).application.yaml"]
			artifact: path: ArtifactPath
		}
	}
}
```
```bash
EOF
```

## Inspecting the TaskSet

Our customized `#ComponentConfig` results in the following `TaskSet`.

{{% alert title="Note" color="info" %}}
The `application` and `application-artifact` tasks near the end contain the
configured `Application` resource and the artifact that writes it.
{{% /alert %}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

```bash
holos cue export --expression holos --out=yaml ./components/podinfo
```

{{% /tab %}}
{{% tab header="Output" %}}

```yaml {linenos=inline}
apiVersion: v1beta1
kind: TaskSet
metadata:
  name: podinfo
spec:
  tasks:
    deploy:
      kind: Artifact
      artifact:
        path: components/podinfo/podinfo.gen.yaml
      inputs:
        - podinfo.gen.yaml
    helm:
      kind: Helm
      helm:
        chart:
          name: podinfo
          version: 6.6.2
          release: podinfo
          repository:
            name: podinfo
            url: https://stefanprodan.github.io/podinfo
        values:
          ui:
            message: Hello World
        enableHooks: false
        pull:
          dedupe: true
      output: helm.gen.yaml
    resources:
      kind: Resources
      output: resources.gen.yaml
      resources: {}
    kustomize:
      kind: Kustomize
      inputs:
        - helm.gen.yaml
        - resources.gen.yaml
      kustomize:
        kustomization:
          apiVersion: kustomize.config.k8s.io/v1beta1
          kind: Kustomization
          resources:
            - helm.gen.yaml
            - resources.gen.yaml
      output: podinfo.gen.yaml
    application:
      kind: Resources
      output: podinfo.application.yaml
      resources:
        Application:
          podinfo:
            apiVersion: argoproj.io/v1alpha1
            kind: Application
            metadata:
              name: podinfo
              namespace: argocd
            spec:
              destination:
                server: https://kubernetes.default.svc
              project: default
              source:
                path: deploy/components/podinfo
                repoURL: https://example.com/example.git
                targetRevision: main
    application-artifact:
      kind: Artifact
      artifact:
        path: gitops/podinfo.application.gen.yaml
      inputs:
        - podinfo.application.yaml
buildContext:
  tempDir: ${TEMP_DIR_PLACEHOLDER}
  rootDir: ${ROOT_DIR_PLACEHOLDER}
  leafDir: ${LEAF_DIR_PLACEHOLDER}
  holosExecutable: holos
```

{{% /tab %}}
{{< /tabpane >}}

## Rendering manifests

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

```bash
holos render platform
```

{{% /tab %}}
{{% tab header="Output" %}}

```
rendered podinfo
wrote deploy/holos.manifest.json: 2 entries, tree 8ddd01e5a24268b205c371ee57515b63f659f22960a153b37e805599e7cef042
rendered platform: 7 tasks, 7 ran, 0 reused a run
```

Holos prints how long each step took, and this page leaves the times out.

{{% /tab %}}
{{< /tabpane >}}

## Reviewing the Application

The tasks we added to `#ComponentConfig` will produce an ArgoCD Application
resource for every component in the platform.  The output in this example is
located at:

```text
deploy/gitops/podinfo.application.gen.yaml
```
```yaml {linenos=inline}
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
    name: podinfo
    namespace: argocd
spec:
    destination:
        server: https://kubernetes.default.svc
    project: default
    source:
        path: deploy/components/podinfo
        repoURL: https://example.com/example.git
        targetRevision: main
```

[Application]: https://argo-cd.readthedocs.io/en/stable/user-guide/application-specification/
[Task]: {{< relref "../../api/core.md#type-task" >}}
[TaskSet]: {{< relref "../../api/core.md#type-taskset" >}}
[ComponentConfig]: {{< relref "../../api/author.md#type-componentconfig" >}}
