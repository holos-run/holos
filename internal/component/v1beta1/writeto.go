package v1beta1

import (
	"path/filepath"

	"github.com/holos-run/holos/internal/errors"
)

// RelWriteTo returns writeTo relative to root, so that the AbsWriteTo of the
// build options, which joins the write-to directory onto the root, resolves an
// absolute writeTo to itself.  The platform engine and holos render component
// resolve a v1beta1 write-to once here, so the v1beta1 sinks, the engine's
// opaque v1alpha5 and v1alpha6 BuildPlans and the legacy store hook all see the
// same directory; the holos, v1alpha5 and v1alpha6 packages are unchanged.  A
// relative writeTo is returned as given.
func RelWriteTo(root, writeTo string) (string, error) {
	if !filepath.IsAbs(writeTo) {
		return writeTo, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", errors.Format("could not resolve platform root %s: %w", root, err)
	}
	rel, err := filepath.Rel(absRoot, filepath.Clean(writeTo))
	if err != nil {
		return "", errors.Format("could not resolve write-to %s: %w", writeTo, err)
	}
	return rel, nil
}
