---
title: Signed Modules
description: Check who made the CUE modules of a platform
weight: 720
---
CUE records no digest and checks no signature of a module.  Holos adds both:
`holos module check` verifies the modules that a platform imports, and
`holos render platform` then refuses any other content.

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

The check works the same with a mirror that `cue mod mirror` made, if the
mirror supports the referrers of OCI 1.1.  Without the signatures, it fails.

When a platform renders more than one cluster, check the components of one
cluster at a time with `--selector`, since each cluster can have the same object.

`holos cue` checks nothing.  A validator that runs `holos cue vet` uses the
modules of its policy as they are in CUE's cache, so keep a policy in the
platform's own repository.

`holos module check --help` lists everything that it refuses.
