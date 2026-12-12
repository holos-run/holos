---
title: Local Cluster
description: Build a local cluster for use with Holos.
weight: 50
---
In this guide we'll set up a local k3d cluster to apply and explore the
configuration described in our other guides.  After completing this guide you'll
have a standard Kubernetes API server with proper DNS and TLS certificates.
You'll be able to easily reset the cluster to a known good state to iterate on
your own Platform.

The [Glossary] page defines capitalized terms such as Platform and Component.

## Reset the Cluster

If you've already followed this guide, reset the cluster by running the
following commands.  Skip this section if you're creating a cluster for the
first time.

First, delete the cluster.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

```bash
k3d cluster delete workload
```

{{% /tab %}}
{{% tab header="Output" %}}

```text {linenos=inline}
INFO[0000] Deleting cluster 'workload'
INFO[0000] Deleting cluster network 'k3d-workload'
INFO[0000] Deleting 1 attached volumes...
INFO[0000] Removing cluster details from default kubeconfig...
INFO[0000] Removing standalone kubeconfig file (if there is one)...
INFO[0000] Successfully deleted cluster workload!
```

{{% /tab %}}
{{< /tabpane >}}

Then create the cluster again.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

```bash
k3d cluster create workload \
  --registry-use k3d-registry.holos.localhost:5100 \
  --port "443:443@loadbalancer" \
  --k3s-arg "--disable=traefik@server:0"
```

{{% /tab %}}
{{% tab header="Output" %}}

```text {linenos=inline}
INFO[0000] portmapping '443:443' targets the loadbalancer: defaulting to [servers:*:proxy agents:*:proxy]
INFO[0000] Prep: Network
INFO[0000] Created network 'k3d-workload'
INFO[0000] Created image volume k3d-workload-images
INFO[0000] Starting new tools node...
INFO[0000] Starting node 'k3d-workload-tools'
INFO[0001] Creating node 'k3d-workload-server-0'
INFO[0001] Creating LoadBalancer 'k3d-workload-serverlb'
INFO[0001] Using the k3d-tools node to gather environment information
INFO[0001] HostIP: using network gateway 172.17.0.1 address
INFO[0001] Starting cluster 'workload'
INFO[0001] Starting servers...
INFO[0001] Starting node 'k3d-workload-server-0'
INFO[0003] All agents already running.
INFO[0003] Starting helpers...
INFO[0003] Starting node 'k3d-workload-serverlb'
INFO[0009] Injecting records for hostAliases (incl. host.k3d.internal) and for 3 network members into CoreDNS configmap...
INFO[0012] Cluster 'workload' created successfully!
INFO[0012] You can now use it like this:
kubectl cluster-info
```

{{% /tab %}}
{{< /tabpane >}}

Finally, add your trusted certificate authority.

{{< tabpane text=true persist="disabled" >}}
{{% tab header="Command" %}}

```bash
kubectl apply --server-side=true -f "$(mkcert -CAROOT)/namespace.yaml"
kubectl apply --server-side=true -n cert-manager -f "$(mkcert -CAROOT)/local-ca.yaml"
```

{{% /tab %}}
{{% tab header="Output" %}}

```text {linenos=inline}
namespace/cert-manager serverside-applied
secret/local-ca serverside-applied
```

{{% /tab %}}
{{< /tabpane >}}

You're back to the same state as the first time you completed this guide.

## What you'll need {#requirements}

You'll need the following tools installed to complete this guide.

1. [holos]({{< relref "../tutorial/setup.md" >}}) - to build the platform.
2. [helm](https://helm.sh/docs/intro/install/) - to render Holos components that wrap upstream Helm charts.
3. [k3d](https://k3d.io/#installation) - to provide a k8s api server.
4. [OrbStack](https://docs.orbstack.dev/install) or [Docker](https://docs.docker.com/get-docker/) - to use k3d.
5. [kubectl](https://kubernetes.io/docs/tasks/tools/) - to interact with the k8s api server.
6. [mkcert](https://github.com/FiloSottile/mkcert?tab=readme-ov-file#installation) - to make trusted TLS certificates.
7. [jq](https://jqlang.github.io/jq/download/) - to fiddle with JSON output.

## Configure DNS {#configure-dns}

Configure your machine to resolve `*.holos.localhost` to your loopback
interface.  This is necessary for requests to reach the workload cluster.  Save
this script to a file and execute it.

```bash {linenos=inline}
#! /bin/bash
#

set -euo pipefail

tmpdir="$(mktemp -d)"
finish() {
  [[ -d "$tmpdir" ]] && rm -rf "$tmpdir"
}
trap finish EXIT
cd "$tmpdir"

brew install dnsmasq

cat <<EOF >"$(brew --prefix)/etc/dnsmasq.d/holos.localhost.conf"
# Refer to https://holos.run/docs/holos/v1alpha5/topics/local-cluster/
address=/holos.localhost/127.0.0.1
EOF

if [[ -r /Library/LaunchDaemons/homebrew.mxcl.dnsmasq.plist ]]; then
  echo "dnsmasq already configured"
else
  sudo cp "$(brew list dnsmasq | grep 'dnsmasq.plist$')" \
    /Library/LaunchDaemons/homebrew.mxcl.dnsmasq.plist
  sudo launchctl unload /Library/LaunchDaemons/homebrew.mxcl.dnsmasq.plist
  sudo launchctl load /Library/LaunchDaemons/homebrew.mxcl.dnsmasq.plist
  dscacheutil -flushcache
  echo "dnsmasq configured"
fi

sudo mkdir -p /etc/resolver
sudo tee /etc/resolver/holos.localhost <<EOF
domain holos.localhost
nameserver 127.0.0.1
EOF
sudo killall -HUP mDNSResponder

echo "all done."
```

## Create the Cluster {#create-the-cluster}

The Workload Cluster is where your applications and services will be deployed.
In production this is usually an EKS, GKE, or AKS cluster.

{{% alert title="Tip" color="success" %}}

Holos supports all compliant Kubernetes clusters. Holos was developed and tested
on GKE, EKS, Talos, k3s, and Kubeadm clusters.

{{% /alert %}}

Create a local registry to speed up image builds and pulls.

```bash
k3d registry create registry.holos.localhost --port 5100
```

Create the workload cluster configured to use the local registry.

```bash
k3d cluster create workload \
  --registry-use k3d-registry.holos.localhost:5100 \
  --port "443:443@loadbalancer" \
  --k3s-arg "--disable=traefik@server:0"
```

Traefik is disabled because Istio provides the same functionality.

## Setup Root CA {#setup-root-ca}

Platforms most often use cert-manager to issue tls certificates.  The browser
and tools we're using need to trust these certificates to work together.
Generate a local, trusted root certificate authority with the following script.

Admin access is necessary for `mkcert` to manage the certificate into your trust
stores.

```bash
sudo -v
```

Manage the local CA and copy the CA key to the workload cluster so that cert
manager can manage trusted certificates.

Save this script to a file and execute it to configure a trusted certificate
authority.

```bash {linenos=inline}
#! /bin/bash
#

set -euo pipefail

mkcert --install

tmpdir="$(mktemp -d)"
finish() {
  [[ -d "$tmpdir" ]] && rm -rf "$tmpdir"
}
trap finish EXIT
cd "$tmpdir"

# Create the local CA Secret with ca.crt, tls.crt, tls.key

mkdir local-ca
cd local-ca
CAROOT="$(mkcert -CAROOT)"
cp -p "${CAROOT}/rootCA.pem" ca.crt
cp -p "${CAROOT}/rootCA.pem" tls.crt
cp -p "${CAROOT}/rootCA-key.pem" tls.key
kubectl create secret generic --from-file=.  --dry-run=client -o yaml local-ca > ../local-ca.yaml
echo 'type: kubernetes.io/tls' >> ../local-ca.yaml

cd ..

cat <<EOF > namespace.yaml
apiVersion: v1
kind: Namespace
metadata:
  labels:
    kubernetes.io/metadata.name: cert-manager
  name: cert-manager
spec:
  finalizers:
  - kubernetes
EOF
kubectl apply --server-side=true -f namespace.yaml
kubectl apply -n cert-manager --server-side=true -f local-ca.yaml

# Save the Secret to easily reset the cluster later.
install -m 0644 namespace.yaml "${CAROOT}/namespace.yaml"
install -m 0600 local-ca.yaml "${CAROOT}/local-ca.yaml"
```

{{% alert title="Warning" color="warning" %}}

Take care to run the local-ca script each time you create the workload cluster
so that Certificates are issued correctly.

{{% /alert %}}

## Clean Up {#clean-up}

If you'd like to clean up the resources you created in this guide, remove them
with:

```bash
k3d cluster delete workload
```

## Next Steps

Now that you have a real cluster, apply and explore the manifests Holos renders
in the [Tutorial].

[Glossary]: {{< relref "../glossary.md" >}}
[Tutorial]: {{< relref "../tutorial/_index.md" >}}
