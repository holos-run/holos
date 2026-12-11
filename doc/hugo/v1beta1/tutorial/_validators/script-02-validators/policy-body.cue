package policy

import apps "k8s.io/api/apps/v1"

// Organize by kind then name to avoid conflicts.
kind: [KIND=string]: [NAME=string]: {...}

// Useful when one component manages the same resource kind and name across
// multiple namespaces.
let KIND = kind
namespace: [NS=string]: KIND

// Block Secret resources. kind will not unify with "Secret"
kind: secret: [NAME=string]: kind: "Use an ExternalSecret instead.  Forbidden by security policy.  secret/\(NAME)"

// Validate Deployment against Kubernetes type definitions.
kind: deployment: [_]: apps.#Deployment
