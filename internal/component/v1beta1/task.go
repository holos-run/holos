package v1beta1

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/util"
)

// TaskEnv carries what the platform engine sets on the run of one task.  The
// zero value runs the task as holos render component does on its own.
type TaskEnv struct {
	// ID names the task in log and error messages, the canonical ID
	// <component-key>:<task-name> in the platform engine (schema.md D3).
	ID string
	// ChartDir is the chart directory a Helm task renders, resolved by the
	// platform engine: the chart committed in the component, or the cache path
	// a shared vendor task pulled (rendering.md step 3).  A Helm task with a
	// ChartDir never pulls.
	ChartDir string
}

// Runner returns the run of task name, for the scheduler of package dag.  The
// run of an Artifact task writes nothing: the TaskSet holds the artifact until
// [TaskSet.WriteHeld].
func (b *TaskSet) Runner(name string, env TaskEnv) func(context.Context) error {
	t := &taskRunner{
		name:        name,
		taskSetName: b.Metadata.Name,
		task:        b.Spec.Tasks[name],
		opts:        b.Opts,
		sharedSave:  b.sharedSave,
		hold:        b.hold,
		env:         env,
	}
	return t.run
}

// taskRunner executes one [core.Task].
type taskRunner struct {
	name        string
	taskSetName string
	task        core.Task
	opts        holos.BuildOpts
	// sharedSave materializes a store path into the shared build temp
	// directory at most once across concurrent tasks.
	sharedSave func(dir, path string) error
	// hold holds the artifact of an Artifact task until every task succeeded.
	hold func(*HeldArtifact)
	env  TaskEnv
}

// id uniquely identifies the task for log and error messages.
func (t *taskRunner) id() string {
	if t.env.ID != "" {
		return t.env.ID
	}
	return fmt.Sprintf("%s:%s/%s", t.opts.Leaf(), t.taskSetName, t.name)
}

// forID returns " for <id>" for a message about a task running on its own,
// and nothing in the platform engine, whose error names the task already.
func (t *taskRunner) forID() string {
	if t.env.ID != "" {
		return ""
	}
	return " for " + t.id()
}

func (t *taskRunner) tempDir() (string, error) {
	if tempDir := t.opts.TempDir(); tempDir == "" {
		return "", errors.Format("missing build context temp directory")
	} else {
		return tempDir, nil
	}
}

func (t *taskRunner) run(ctx context.Context) error {
	log := logger.FromContext(ctx)
	log.DebugContext(ctx, fmt.Sprintf("task %s starting", t.id()))
	// The platform engine names the task in its own error, so the message
	// names it only when the task runs on its own.
	msg := "could not build " + t.id() + ": "
	if t.env.ID != "" {
		msg = ""
	}
	switch t.task.Kind {
	case "Resources":
		if err := t.resources(); err != nil {
			return errors.Format("%scould not generate resources: %w", msg, err)
		}
	case "Data":
		if err := t.data(); err != nil {
			return errors.Format("%scould not generate data: %w", msg, err)
		}
	case "Helm":
		if err := t.helm(ctx); err != nil {
			return errors.Format("%scould not generate helm: %w", msg, err)
		}
	case "File":
		if err := t.file(); err != nil {
			return errors.Format("%scould not generate file: %w", msg, err)
		}
	case "Kustomize":
		if err := t.kustomize(ctx); err != nil {
			return errors.Format("%scould not kustomize: %w", msg, err)
		}
	case "Join":
		if err := t.join(); err != nil {
			return errors.Format("%scould not join: %w", msg, err)
		}
	case "Command":
		if err := t.command(ctx); err != nil {
			return errors.Format("%scould not run command: %w", msg, err)
		}
	case "Artifact":
		if err := t.artifact(); err != nil {
			return errors.Format("%scould not write artifact: %w", msg, err)
		}
	default:
		return errors.Format("%sunsupported kind %s", msg, t.task.Kind)
	}
	log.DebugContext(ctx, fmt.Sprintf("task %s finished ok", t.id()))
	return nil
}

// resources marshals kubernetes resources defined in CUE into the output.
func (t *taskRunner) resources() error {
	var size int
	for _, m := range t.task.Resources {
		size += len(m)
	}
	list := make([]core.Resource, 0, size)

	// Sort by kind, then by label, so the output bytes are the same on each
	// run, whatever the order of map iteration.
	for _, kind := range slices.Sorted(maps.Keys(t.task.Resources)) {
		m := t.task.Resources[kind]
		for _, label := range slices.Sorted(maps.Keys(m)) {
			list = append(list, m[label])
		}
	}

	msg := fmt.Sprintf("could not generate %s%s", t.task.Output, t.forID())

	data, err := marshalResources(list)
	if err != nil {
		return errors.Format("%s: %w", msg, err)
	}

	if err := t.opts.Store.Set(string(t.task.Output), data); err != nil {
		return errors.Format("%s: %w", msg, err)
	}

	return nil
}

// data marshals the value defined in CUE into the output.
func (t *taskRunner) data() error {
	data, err := marshalData(t.task.Data)
	if err != nil {
		return errors.Wrap(err)
	}
	if err := t.opts.Store.Set(string(t.task.Output), data); err != nil {
		return errors.Wrap(err)
	}
	return nil
}

// file reads a file from the component directory into the output.
func (t *taskRunner) file() error {
	data, err := os.ReadFile(filepath.Join(t.opts.AbsLeaf(), string(t.task.File.Source)))
	if err != nil {
		return errors.Wrap(err)
	}
	if err := t.opts.Store.Set(string(t.task.Output), data); err != nil {
		return errors.Wrap(err)
	}
	return nil
}

// kustomize executes the kustomize command in an isolated temporary directory
// and captures standard output.
func (t *taskRunner) kustomize(ctx context.Context) error {
	store := t.opts.Store
	msg := fmt.Sprintf("could not transform %s%s", t.task.Output, t.forID())

	// Unlike other tasks, kustomize operates in a dedicated temporary directory.
	tempDir, err := os.MkdirTemp("", "holos.kustomize")
	if err != nil {
		return errors.Wrap(err)
	}
	defer util.Remove(ctx, tempDir)

	// Write the kustomization
	data, err := marshalYAML(t.task.Kustomize.Kustomization)
	if err != nil {
		return errors.Format("%s: %w", msg, err)
	}
	path := filepath.Join(tempDir, "kustomization.yaml")
	if err := os.WriteFile(path, data, 0666); err != nil {
		return errors.Format("%s: %w", msg, err)
	}

	// Write additional files, e.g. patch files.
	for name, content := range t.task.Kustomize.Files {
		path := filepath.Join(tempDir, string(name))
		if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
			return errors.Format("%s: %w", msg, err)
		}
		if err := os.WriteFile(path, []byte(content), 0666); err != nil {
			return errors.Format("%s: %w", msg, err)
		}
	}

	// Write the inputs
	for _, input := range t.task.Inputs {
		if err := store.Save(tempDir, string(input)); err != nil {
			return errors.Format("%s: %w", msg, err)
		}
	}

	// Execute kustomize
	r, err := util.RunCmdW(ctx, t.opts.Stderr, "kubectl", "kustomize", tempDir)
	if err != nil {
		return errors.Format("%s: could not run kustomize: %w", msg, err)
	}

	// Store the artifact
	if err := store.Set(string(t.task.Output), r.Stdout.Bytes()); err != nil {
		return errors.Format("%s: %w", msg, err)
	}

	return nil
}

// join concatenates the inputs into the output with a separator.
func (t *taskRunner) join() error {
	store := t.opts.Store
	s := make([][]byte, 0, len(t.task.Inputs))
	for _, input := range t.task.Inputs {
		if data, ok := store.Get(string(input)); ok {
			s = append(s, data)
		} else {
			return errors.Format("missing input %s", input)
		}
	}
	tempDir, err := t.tempDir()
	if err != nil {
		return errors.Wrap(err)
	}
	// Join the inputs
	data := bytes.Join(s, []byte(t.task.Join.Separator))
	// Save the output to the filesystem.
	outPath := filepath.Join(tempDir, string(t.task.Output))
	if err := os.MkdirAll(filepath.Dir(outPath), 0o777); err != nil {
		return errors.Wrap(err)
	}
	if err := os.WriteFile(outPath, data, 0o666); err != nil {
		return errors.Wrap(err)
	}
	// Store the output in the artifact map.
	if err := store.Load(tempDir, string(t.task.Output)); err != nil {
		return errors.Wrap(err)
	}
	return nil
}

// command executes a user defined command with the working directory set to
// the platform root.  Declared inputs are materialized in the build temp dir
// before the command runs.  A command with an output generates or transforms;
// a command with only inputs validates.
func (t *taskRunner) command(ctx context.Context) error {
	store := t.opts.Store

	tempDir, err := t.tempDir()
	if err != nil {
		return errors.Wrap(err)
	}

	args := t.task.Command.Args
	if len(args) < 1 {
		return errors.Format("command args length must be at least 1")
	}

	// Write the inputs.  Materialization goes through sharedSave because
	// concurrent command tasks share the build temp directory and may consume
	// the same input path.
	for _, input := range t.task.Inputs {
		if err := t.sharedSave(tempDir, string(input)); err != nil {
			return errors.Wrap(err)
		}
	}

	// Set the command working directory to the platform root and wire stdin
	// to the named input.
	preRun := func(c *exec.Cmd) error {
		c.Dir = t.opts.Root()
		if stdin := string(t.task.Command.Stdin); stdin != "" {
			data, ok := store.Get(stdin)
			if !ok {
				return errors.Format("stdin input %s not found in the artifact store", stdin)
			}
			c.Stdin = bytes.NewReader(data)
		}
		return nil
	}
	r, err := util.RunCmdFunc(ctx, t.opts.Stderr, args[0], args[1:], preRun)
	if err != nil {
		return errors.Wrap(err)
	}

	// A command with no output validates; there is nothing to store.
	output := string(t.task.Output)
	if output == "" {
		return nil
	}

	// Save the output.
	outPath := filepath.Join(tempDir, output)
	if t.task.Command.IsStdoutOutput {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o777); err != nil {
			return errors.Wrap(err)
		}
		if err := os.WriteFile(outPath, r.Stdout.Bytes(), 0o666); err != nil {
			return errors.Wrap(err)
		}
	}
	if err := store.Load(tempDir, output); err != nil {
		return errors.Wrap(err)
	}

	return nil
}
