---
title: Private Helm
description: Private Helm Repositories
weight: 700
---

<!-- cspell:ignore cret -->

Holos supports private Helm repositories accessed with http basic
authentication.  This page configures a component that pulls a chart from such
a repository, and verifies it against a [ChartMuseum] server you run on a
[Local Cluster].

## Configuration

Holos uses the Helm SDK and defers to it for authentication to private
repositories.  The `repository` of a chart takes http basic authentication
credentials from a literal `value` or from an environment variable named by
`fromEnv`.  Keep passwords out of your configuration: use `fromEnv` for the
password, and the render reads the variable when it pulls the chart.  See `Auth`
in the [core schema]({{< relref "../api/core.md" >}}).

For example, the following component causes `holos` to get the `admin` password
from the `HOLOS_TEST_PASS` environment variable.  Create a platform and the
component directory with the `typemeta` files that every v1beta1 component
needs.  The [Hello Holos]({{< relref "../tutorial/hello-holos.md" >}})
tutorial explains them.

```bash
holos init platform v1beta1
mkdir -p components/private-chart
cat <<EOF > components/private-chart/typemeta.yaml
```
```yaml
apiVersion: v1beta1
kind: TaskSet
```
```bash
EOF
cat <<EOF > components/private-chart/typemeta.cue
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
cat <<EOF > components/private-chart/private-chart.cue
```
```cue {linenos=inline}
package holos

holos: Helm.TaskSet

// Test holos can access a private repository with basic auth.
Helm: #Helm & {
	Chart: {
		name:    "mychart"
		version: "0.1.0"
		repository: {
			name: "holos-test"
			url:  "http://localhost:8080"
			// auth: username: fromEnv: "HOLOS_TEST_USER"
			auth: username: value:   "admin"
			auth: password: fromEnv: "HOLOS_TEST_PASS"
		}
	}
}
```
```bash
EOF
```

Register the component with the platform.

```bash
cat <<EOF > platform/private-chart.cue
```
```cue {linenos=inline}
package holos

platform: components: "private-chart": {
	name: "private-chart"
	path: "components/private-chart"
}
```
```bash
EOF
```

## Verification

Verify `holos` can access a private Helm repository by setting [ChartMuseum] up
on a [Local Cluster].  The chart repository requires basic authentication.  This
page reaches it over plain http through a port forward to keep the setup short.
The same configuration works with an https URL when you expose the repository
through a gateway with a certificate your machine trusts.

Create a namespace and a Secret that holds the credentials of the repository.
The password here is an example, so use your own.

```bash
kubectl create namespace holos
kubectl --namespace holos create secret generic chartmuseum-auth \
  --from-literal=user=admin --from-literal=password=s3cret-example
```
```text
namespace/holos created
secret/chartmuseum-auth created
```

Install ChartMuseum with its API enabled and basic authentication from the Secret.

```bash
helm repo add chartmuseum https://chartmuseum.github.io/charts
helm install chartmuseum chartmuseum/chartmuseum --namespace holos \
  --set env.open.DISABLE_API=false \
  --set env.existingSecret=chartmuseum-auth \
  --set env.existingSecretMappings.BASIC_AUTH_USER=user \
  --set env.existingSecretMappings.BASIC_AUTH_PASS=password \
  --wait --timeout 3m
```
```text
"chartmuseum" has been added to your repositories
NAME: chartmuseum
LAST DEPLOYED: Mon Dec  7 22:31:25 2026
NAMESPACE: holos
STATUS: deployed
REVISION: 1
TEST SUITE: None
NOTES:
** Please be patient while the chart is being deployed **
```

Helm also prints a longer note about how to reach the service.  Forward a local
port to the service.  Leave this command running in a second terminal.

```bash
kubectl --namespace holos port-forward svc/chartmuseum 8080:8080
```

The repository refuses a request with no credentials, and accepts the password.

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:8080/index.yaml
curl -s -o /dev/null -w '%{http_code}\n' --user admin:s3cret-example http://localhost:8080/index.yaml
```
```text
401
200
```

Create a chart:

```bash
helm create mychart
```
```text
Creating mychart
```

Package it up.

```bash
helm package mychart
```
```text
Successfully packaged chart and saved it to: /path/to/mychart-0.1.0.tgz
```

Publish it.

```bash
curl --user "admin:s3cret-example" --data-binary "@mychart-0.1.0.tgz" http://localhost:8080/api/charts
```
```json
{"saved":true}
```

Render the platform without the password.  Holos reports the error from the
repository.

Holos caches each chart it pulls in `~/.cache/holos/charts`, or in
`$XDG_CACHE_HOME/holos/charts` when you set `XDG_CACHE_HOME`.  The cache belongs
to your user, so if you ever pulled this chart before, the render succeeds
without asking the repository.  To see the 401, remove the cache first.

```bash
rm -rf ~/.cache/holos/charts
```

```bash
holos render platform
```
```text
error at v1beta1/engine/engine.go:240: task holos.internal:pull-mychart-d1bb2bdfb653 failed: could not cache chart: internal/helm/helm.go:62: failed to pull chart: looks like "http://localhost:8080" is not a valid chart repository or cannot be reached: failed to fetch http://localhost:8080/index.yaml : 401 Unauthorized
```

The task name `pull-mychart-d1bb2bdfb653` ends in a hash, which can differ on
your machine.  When the chart is not cached, a wrong password in
`HOLOS_TEST_PASS` fails with the same error.
Render with the right password.  Holos also prints how long each step took, and
the times differ on every run.

```bash
HOLOS_TEST_PASS=s3cret-example holos render platform
```
```text
rendered private-chart
wrote deploy/holos.manifest.json: 1 entry, tree df5bafc3e63f8b196d8ad35599aee69c26d65202ab2e6ecfc673c62ab218515f
rendered platform: 5 tasks, 5 ran, 0 reused a run
```

Holos prints how long each step took, and this page leaves the times out.

Check the chart was pulled and cached:

```shell
tree ./components/private-chart/vendor
```
```text
./components/private-chart/vendor
└── 0.1.0
    └── mychart
        ├── Chart.yaml
        ├── templates
        │   ├── NOTES.txt
        │   ├── _helpers.tpl
        │   ├── deployment.yaml
        │   ├── hpa.yaml
        │   ├── ingress.yaml
        │   ├── service.yaml
        │   ├── serviceaccount.yaml
        │   └── tests
        │       └── test-connection.yaml
        └── values.yaml

5 directories, 10 files
```

The rendered manifests are in `deploy/components/private-chart/private-chart.gen.yaml`.
Apply them to the cluster to finish.

```bash
kubectl apply --server-side=true -f deploy/components/private-chart
```
```text
serviceaccount/mychart serverside-applied
service/mychart serverside-applied
deployment.apps/mychart serverside-applied
```

## Clean Up

Stop the port forward, then remove what you created:

```bash
kubectl delete -f deploy/components/private-chart
helm uninstall chartmuseum --namespace holos
helm repo remove chartmuseum
```

[Local Cluster]: {{< relref "./local-cluster.md" >}}
[ChartMuseum]: https://chartmuseum.com/docs/
