package engine

import (
	"runtime"

	"github.com/holos-run/holos/internal/errors"
)

// surface wraps err with the caller's location even when err already wraps
// an [errors.ErrorAt].  The top level error handler reports the outermost
// ErrorAt, so without surface it would report the innermost message and drop
// the component key or canonical ID the engine adds.  CUE error details stay
// reachable through Unwrap.
func surface(err error) error {
	if err == nil {
		return nil
	}
	if at, ok := err.(*errors.ErrorAt); ok {
		return at
	}
	at := &errors.ErrorAt{Err: err}
	if _, file, line, ok := runtime.Caller(1); ok {
		at.Source = errors.Source{File: file, Line: line}
	}
	return at
}

// message returns the message of err without the source location of an
// outermost [errors.ErrorAt].
func message(err error) string {
	if at, ok := err.(*errors.ErrorAt); ok {
		return at.Err.Error()
	}
	return err.Error()
}

// annotated is an error with a message of its own that unwraps to the error
// it annotates, so CUE error details stay reachable.
type annotated struct {
	msg string
	err error
}

func (a *annotated) Error() string { return a.msg }
func (a *annotated) Unwrap() error { return a.err }

// annotate prefixes the message of err, without err's own source location.
func annotate(prefix string, err error) error {
	return &annotated{msg: prefix + ": " + message(err), err: err}
}
