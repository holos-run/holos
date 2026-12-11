mkdir -p crd-import
curl -fsSL -o crd-import/bundle.yaml https://raw.githubusercontent.com/external-secrets/external-secrets/v0.10.5/deploy/crds/bundle.yaml
awk 'BEGIN {RS="\n---\n"} /name: externalsecrets.external-secrets.io/ {print}' crd-import/bundle.yaml > crd-import/crd.yaml
cue export crd-import/crd.yaml --out json -e '[for v in spec.versions if v.name == "v1beta1" {v.schema.openAPIV3Schema}][0]' > crd-import/schema.json
cue import -f -p v1beta1 --path '#ExternalSecret:' -o crd-import/types_gen.cue jsonschema: crd-import/schema.json
head -n 14 crd-import/types_gen.cue
