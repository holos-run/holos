---
title: OCI Helm Charts
description: OCI Helm Charts
weight: 710
---
Holos supports OCI Helm charts.  Use the following example to get started.

```bash
mkdir -p oci-helm && cd oci-helm
holos init platform v1beta1
```

A v1beta1 component needs `typemeta.yaml` and `typemeta.cue`, which tell holos
the component produces a `TaskSet`.  See [Hello Holos]({{< relref "../tutorial/hello-holos.md" >}})
for what each file does.

```bash
mkdir -p components/podinfo-oci
cat <<EOF > components/podinfo-oci/typemeta.yaml
```
```yaml
apiVersion: v1beta1
kind: TaskSet
```
```bash
EOF
```

```bash
cat <<EOF > components/podinfo-oci/typemeta.cue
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

Configure the chart.  The chart name is an `oci://` URL.

```bash
cat <<EOF > components/podinfo-oci/podinfo-oci.cue
```
```cue {linenos=inline}
package holos

holos: Component.TaskSet

Component: #Helm & {
	Name: "podinfo-oci"
	Chart: {
		name:    "oci://ghcr.io/stefanprodan/charts/podinfo"
		release: "podinfo"
		version: "6.6.2"
	}
}
```
```bash
EOF
```

Register the component with the platform.

```bash
cat <<EOF >platform/podinfo-oci.cue
```
```cue {linenos=inline}
package holos

// The key podinfo names this component in the platform.
platform: components: podinfo: {
	name: "podinfo-oci"
	path: "components/podinfo-oci"
}
```
```bash
EOF
```

The OCI chart is cached in the vendor directory and rendered.

```bash
holos render platform
```

```text
Pulled: ghcr.io/stefanprodan/charts/podinfo:6.6.2
Digest: sha256:83295d47de6d6ca634ed4b952a7572fc176bcc38854d0c11ca0fa197bc5f1154
rendered podinfo-oci
wrote deploy/holos.manifest.json: 1 entry, tree 67eaf5ef9c3fdba7eb1bb6c66ecdaf043f567a26e9c24fbe0f9cd319f2e41bcd
rendered platform: 5 tasks, 5 ran, 0 reused a run
```

The render prints how long each step took, and this page leaves that out.  The
rendered manifest is `deploy/components/podinfo-oci/podinfo-oci.gen.yaml`.
