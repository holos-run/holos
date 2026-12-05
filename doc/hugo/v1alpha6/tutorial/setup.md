---
title: Setup
description: Install Holos and build the initial structure.
weight: 20
---
## Installing

Holos is a single executable that can be installed via:

{{< tabpane text=true persist="disabled" >}}
{{% tab header="macOS" %}}

```bash
brew install holos-run/tap/holos
```

{{% /tab %}}
{{% tab header="Linux" %}}

Download holos from the [releases] page and place the executable into your shell
path.

{{% /tab %}}
{{% tab header="Windows" %}}

Download holos from the [releases] page and place the executable into your shell
path.

{{% /tab %}}
{{% tab header="Go" %}}

```bash
go install github.com/holos-run/holos/cmd/holos@latest
```

{{% /tab %}}
{{< /tabpane >}}

### Completion

{{% alert title="Tip" color="success" %}}
Completion is automatically enabled if [brew shell
completion](https://docs.brew.sh/Shell-Completion) is also enabled.
{{% /alert %}}

{{< tabpane text=true persist="disabled" >}}
{{% tab header="zsh" %}}

Add the following to `~/.zshrc` if not already present to initialize zsh completion.

```bash
autoload -Uz compinit
compinit
```

Then load holos completion after zsh completion has been initialized.

```bash
source <(holos completion zsh)
```

{{% /tab %}}
{{% tab header="bash" %}}

```bash
source <(holos completion bash)
```

{{% /tab %}}
{{% tab header="fish" %}}

```bash
source <(holos completion fish)
```

{{% /tab %}}
{{% tab header="powershell" %}}

```bash
holos completion powershell | Invoke-Expression
```

{{% /tab %}}
{{< /tabpane >}}

### Dependencies

Install these tools to use Holos's full capabilities:

- [Helm] for chart management and rendering
- [Kubectl] for [kustomize] operations

{{% alert title="Note" color="info" %}}
Holos is tested with Helm `v3.17.3`. If you see `Error: chart requires
kubeVersion` errors, try upgrading Helm.
{{% /alert %}}

## Known Issues

Helm `v3.18.0` has a [known issue](https://github.com/NixOS/nixpkgs/pull/322994) that causes it to produce incorrect output. This may affect Holos users. For more details, see [Holos issue #433](https://github.com/holos-run/holos/issues/433).

## Next Steps

With your platform structure initialized, proceed to [Hello Holos] to learn Helm
chart management.

[Helm]: https://github.com/helm/helm/releases
[Kubectl]: https://kubernetes.io/docs/tasks/tools/
[kustomize]: https://kustomize.io/
[Local Cluster]: {{< relref "../topics/local-cluster.md" >}}
[Hello Holos]: {{< relref "./hello-holos.md" >}}
[releases]: https://github.com/holos-run/holos/releases
[k3d]: https://k3d.io/
[OrbStack]: https://docs.orbstack.dev/install
[Docker]: https://docs.docker.com/get-started/get-docker/
