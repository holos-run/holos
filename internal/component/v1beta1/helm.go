package v1beta1

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	core "github.com/holos-run/holos/api/core/v1beta1"
	"github.com/holos-run/holos/internal/errors"
	"github.com/holos-run/holos/internal/helm"
	"github.com/holos-run/holos/internal/holos"
	"github.com/holos-run/holos/internal/logger"
	"github.com/holos-run/holos/internal/util"
	"gopkg.in/yaml.v3"
	"helm.sh/helm/v3/pkg/cli"
)

// ComponentChartDir returns the chart directory of a Helm task inside its
// component: vendor/<version>/<chart> under the component directory, where
// holos render component caches a pull and where a component commits its
// chart (#273).
func ComponentChartDir(opts holos.BuildOpts, h core.Helm) string {
	return filepath.Join(opts.AbsLeaf(), "vendor", h.Chart.Version, filepath.Base(h.Chart.Name))
}

// PullChart pulls chart into dir/<chart> unless that path exists, and returns
// the path.  The pull runs at most once across processes, guarded by the
// mkdir filesystem lock of [onceWithLock].  A waiter whose lock holder failed
// gets an error, not a missing chart.
func PullChart(ctx context.Context, chart core.Chart, dir string) (string, error) {
	path := filepath.Join(dir, filepath.Base(chart.Name))
	if _, err := os.Stat(path); err == nil {
		return path, nil
	} else if !os.IsNotExist(err) {
		return path, errors.Wrap(err)
	}

	username := chart.Repository.Auth.Username.Value
	if username == "" {
		username = os.Getenv(chart.Repository.Auth.Username.FromEnv)
	}
	password := chart.Repository.Auth.Password.Value
	if password == "" {
		password = os.Getenv(chart.Repository.Auth.Password.FromEnv)
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	err := onceWithLock(logger.FromContext(ctx), ctx, path, func() error {
		return errors.Wrap(helm.PullChart(
			ctx,
			cli.New(),
			chart.Name,
			chart.Version,
			chart.Repository.URL,
			dir,
			username,
			password,
		))
	})
	if err != nil {
		return path, errors.Format("could not cache chart: %w", err)
	}
	return path, nil
}

// helm renders a helm chart into the output.  The chart directory is the one
// the platform engine resolved, or else the component's vendor cache, pulled
// at most once guarded by a filesystem lock.
func (t *taskRunner) helm(ctx context.Context) error {
	h := t.task.Helm
	log := logger.FromContext(ctx)

	cachePath := t.env.ChartDir
	if cachePath == "" {
		var err error
		dir := filepath.Dir(ComponentChartDir(t.opts, h))
		if cachePath, err = PullChart(ctx, h.Chart, dir); err != nil {
			return errors.Wrap(err)
		}
	}

	// Write value files
	tempDir, err := os.MkdirTemp("", "holos.helm")
	if err != nil {
		return errors.Format("could not make temp dir: %w", err)
	}
	defer util.Remove(ctx, tempDir)

	// valueFiles represents the ordered list of value files to pass to helm
	// template -f
	var valueFiles []string

	// valueFiles for the use case of migration from helm value hierarchies.
	for _, valueFile := range h.ValueFiles {
		var data []byte
		switch valueFile.Kind {
		case "Values":
			if data, err = yaml.Marshal(valueFile.Values); err != nil {
				return errors.Format("could not marshal value file %s: %w", valueFile.Name, err)
			}
		default:
			return errors.Format("could not marshal value file %s: unknown kind %s", valueFile.Name, valueFile.Kind)
		}

		valuesPath := filepath.Join(tempDir, valueFile.Name)
		if err := os.WriteFile(valuesPath, data, 0666); err != nil {
			return errors.Wrap(fmt.Errorf("could not write value file %s: %w", valueFile.Name, err))
		}
		log.DebugContext(ctx, fmt.Sprintf("wrote: %s", valuesPath))
		valueFiles = append(valueFiles, valuesPath)
	}

	// The final values files
	data, err := yaml.Marshal(h.Values)
	if err != nil {
		return errors.Format("could not marshal values: %w", err)
	}

	valuesPath := filepath.Join(tempDir, "values.yaml")
	if err := os.WriteFile(valuesPath, data, 0666); err != nil {
		return errors.Wrap(fmt.Errorf("could not write values: %w", err))
	}
	log.DebugContext(ctx, fmt.Sprintf("wrote: %s", valuesPath))
	valueFiles = append(valueFiles, valuesPath)

	// Run charts
	args := []string{"template"}
	if !h.EnableHooks {
		args = append(args, "--no-hooks")
	}
	for _, apiVersion := range h.APIVersions {
		args = append(args, "--api-versions", apiVersion)
	}
	if kubeVersion := h.KubeVersion; kubeVersion != "" {
		args = append(args, "--kube-version", kubeVersion)
	}
	args = append(args, "--include-crds")
	for _, valueFilePath := range valueFiles {
		args = append(args, "--values", valueFilePath)
	}
	args = append(args,
		"--namespace", h.Namespace,
		"--kubeconfig", "/dev/null",
		"--version", h.Chart.Version,
		h.Chart.Release,
		cachePath,
	)
	helmOut, err := util.RunCmd(ctx, "helm", args...)
	if err != nil {
		stderr := helmOut.Stderr.String()
		lines := strings.Split(stderr, "\n")
		for _, line := range lines {
			log.DebugContext(ctx, line)
			if strings.HasPrefix(line, "Error:") {
				err = fmt.Errorf("%s: %w", line, err)
			}
		}
		return errors.Format("could not run helm template: %w", err)
	}

	// Set the artifact
	if err := t.opts.Store.Set(string(t.task.Output), helmOut.Stdout.Bytes()); err != nil {
		return errors.Format("could not store helm output: %w", err)
	}
	log.Debug("set artifact: " + string(t.task.Output))

	return nil
}

// onceWithLock obtains a filesystem lock with mkdir, then executes fn, which
// must create path.  If the lock is already locked, onceWithLock waits for it
// to be released then returns without calling fn: nil when path exists, an
// error when the holder failed to create it.
func onceWithLock(log *slog.Logger, ctx context.Context, path string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		return errors.Wrap(err)
	}

	// Obtain a lock with a timeout.
	lockDir := path + ".lock"
	log = log.With("lock", lockDir)

	err := os.Mkdir(lockDir, 0777)
	if err == nil {
		defer os.RemoveAll(lockDir)
		log.DebugContext(ctx, fmt.Sprintf("acquired %s", lockDir))
		if err := fn(); err != nil {
			return errors.Wrap(err)
		}
		log.DebugContext(ctx, fmt.Sprintf("released %s", lockDir))
		return nil
	}

	// Wait until the lock is released then return.
	if os.IsExist(err) {
		log.DebugContext(ctx, fmt.Sprintf("blocked %s", lockDir))
		stillBlocked := time.After(5 * time.Second)
		deadLocked := time.After(10 * time.Second)
		for {
			select {
			case <-stillBlocked:
				log.WarnContext(ctx, fmt.Sprintf("waiting for %s to be released", lockDir))
			case <-deadLocked:
				log.WarnContext(ctx, fmt.Sprintf("still waiting for %s to be released (dead lock?)", lockDir))
			case <-time.After(100 * time.Millisecond):
				if _, err := os.Stat(lockDir); os.IsNotExist(err) {
					log.DebugContext(ctx, fmt.Sprintf("unblocked %s", lockDir))
					// The holder removes the lock whether fn succeeded or
					// not.  Only the path tells the waiter which.
					if _, err := os.Stat(path); err != nil {
						return errors.Format("%s: lock holder released %s without creating it: %w", path, lockDir, err)
					}
					return nil
				}
			case <-ctx.Done():
				return errors.Wrap(ctx.Err())
			}
		}
	}

	// Unexpected error
	return errors.Wrap(err)
}
