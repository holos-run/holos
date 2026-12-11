---
title: example-component-integrate
toc_hide: true
hide_summary: true
docsite: false
---
Integrate the `podinfo` component into the platform.

```bash
cat <<EOF >platform/podinfo.cue
```
```cue {linenos=inline}
package holos

Platform: Components: podinfo: {
	name: "podinfo"
	path: "components/podinfo"
}
```
```bash
EOF
```
