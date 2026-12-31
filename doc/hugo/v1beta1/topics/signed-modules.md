---
title: Signed Modules
description: Check who made the CUE modules of a platform
weight: 720
---
CUE records no digest and checks no signature of a module.  Holos adds both:
`holos module check` verifies the modules that a platform imports, and
`holos render platform` then refuses any other content.  The `holos module`
commands need Holos v0.109.0 or later.

Say which key you trust for which modules in `cue.mod/holos.keys`.  This example
trusts the Holos foundation's key.  Get the key from
[holos.run](https://holos.run/security/#foundation-packages), and join the
base64 lines of its PEM file into one:

```shell
echo "packages.holos.run/... $(grep -v -e '---' holos-foundation.pub | tr -d '\n')" > cue.mod/holos.keys
```

A path that ends in `/...` covers every module below it, and a longer path wins
over it.  Two lines with the same path trust both keys.

Then get the modules, check them and render:

```shell
export CUE_REGISTRY=packages.holos.run=quay.io/holos-run
holos cue mod tidy
holos module check
holos render platform
```

The check writes `cue.mod/holos.sum`.  Commit it with `holos.keys`.  A module
that is not in it, or whose content changed, now stops the render.  Run the
check again after you change a version.

In CI, make sure that the committed file is complete:

```shell
holos module check
git diff --exit-code cue.mod/holos.sum
```

The render compares the content of each module with the content hash in
`holos.sum`, not with the digest, since CUE's cache keeps no digest.  A wrong
digest there can't change what renders.  Only the check in CI finds it.

The check works the same with a mirror that `cue mod mirror` made, if the
mirror supports the referrers of OCI 1.1.  Without the signatures, it fails.

Two packages can ask for the same Kubernetes object.  With `holos.sum`, both the
check and `holos render platform` stop when two components have the same object.
The error names the object and both components, and the render writes nothing.

When a platform renders more than one cluster, each cluster can have the same
object.  Give the components of each cluster their own `OutputBaseDir`, as in
[Clusters]({{< relref "structures/clusters.md" >}}), and Holos compares each
cluster on its own.  A platform that writes all clusters to one directory has to
check and render one cluster at a time with `--selector`.

A component has to write to `<base>/components/<name>/` or `<base>/<name>/`, where
`<name>` is its `metadata.name`.  Any other component gives a warning, and its
objects are not compared.

With `holos.sum`, Holos writes the artifacts after every task has run.  A command
that validates an artifact has to take it as an input, not read it from `deploy`.

`holos cue` checks nothing.  A validator that runs `holos cue vet` uses the
modules of its policy as they are in CUE's cache, so keep a policy in the
platform's own repository.

A platform has one major version of each module.  The exception is
`packages.holos.run/shape`, the shared module with the shape of every Holos
package, which writes no object by itself.  With a Holos later than v0.111.0, a
platform can have two major versions of it while its packages move from one to
the other.

`holos module check --help` lists everything that it refuses.

## Raise a version

List the newer versions of your modules, and see who asks for one of them:

```shell
holos module outdated
holos module why coredns
```

A meta-package is a module that pulls in packages whose versions were tested
together.  Each one states the range of versions that it supports.  `outdated`
says whether a newer version is inside every range.  A version outside a range
fails the check.  In a site, raise a version with `holos cue mod get`, and then
check and render again.

A meta-package also records the version and digest of each package that it tested.
Its maintainer raises a package with a test in a site:

```shell
holos module update --site <site directory> coredns
```

This renders a copy of the site with the raised package and runs the site's
`test/cluster.sh` with the directory of the render.  It writes the new version
and digest to the meta-package's `cue.mod/module.cue` only when the test passed.
It never changes a range.
