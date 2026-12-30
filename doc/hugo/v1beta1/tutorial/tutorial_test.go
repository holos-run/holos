// Package main runs the testscripts of the v1beta1 tutorial. Each script
// runs holos, built from this module, and writes the files its page shows
// beside the page, in _<tutorial>/script-<name>/.
//
// The tests need helm and tree on PATH, and network access, which helm uses
// to fetch a chart. HOLOS_UPDATE_SCRIPTS=1 rewrites the files the page shows
// from what the scripts print:
//
//	HOLOS_UPDATE_SCRIPTS=1 go test ./doc/hugo/v1beta1/tutorial/...
package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	cue "cuelang.org/go/cmd/cue/cmd"
	"github.com/holos-run/holos/cmd"
	"github.com/rogpeppe/go-internal/testscript"
)

func TestMain(m *testing.M) {
	holosMain := cmd.MakeMain()

	testscript.Main(m, map[string]func(){
		"holos": func() { os.Exit(holosMain()) },
		"cue":   func() { os.Exit(cue.Main()) },
	})
}

// Run these with go test -v to see the verbose names
func TestHelloHolos(t *testing.T) {
	runTutorial(t, "_hello-holos")
}

func TestHelmValues(t *testing.T) {
	runTutorial(t, "_helm-values")
}

func TestKustomize(t *testing.T) {
	runTutorial(t, "_kustomize")
}

func TestCUE(t *testing.T) {
	runTutorial(t, "_cue")
}

func TestValidators(t *testing.T) {
	runTutorial(t, "_validators")
}

func TestPolicy(t *testing.T) {
	runTutorial(t, "_policy")
}

// runTutorial runs the scripts in examples/ of the tutorial directory dir,
// in order.
func runTutorial(t *testing.T, dir string) {
	t.Helper()
	tutorial := filepath.Join(testDir(t), dir)
	t.Run(dir, func(t *testing.T) {
		for _, file := range sortedTestScripts(t, filepath.Join(tutorial, "examples")) {
			t.Run(strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)), func(t *testing.T) {
				runOneScript(t, tutorial, file)
			})
		}
	})
}

func runOneScript(t *testing.T, dir string, file string) {
	params := testscript.Params{
		Dir:                 "",
		Files:               []string{file},
		RequireExplicitExec: true,
		RequireUniqueNames:  false,
		WorkdirRoot:         dir,
		UpdateScripts:       os.Getenv("HOLOS_UPDATE_SCRIPTS") != "",
		Setup: func(env *testscript.Env) error {
			// Needed for update.sh to determine if we need to update output files.
			env.Setenv("HOLOS_UPDATE_SCRIPTS", os.Getenv("HOLOS_UPDATE_SCRIPTS"))
			// Just like cmd/cue/cmd.TestScript, set up separate cache and config dirs per test.
			env.Setenv("CUE_CACHE_DIR", filepath.Join(env.WorkDir, "tmp/cachedir"))
			configDir := filepath.Join(env.WorkDir, "tmp/configdir")
			env.Setenv("CUE_CONFIG_DIR", configDir)
			return nil
		},
	}

	testscript.Run(t, params)
}

// testDir returns the directory of this file.
func testDir(t *testing.T) string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("could not get runtime caller")
	}
	return filepath.Dir(file)
}

func sortedTestScripts(t *testing.T, dir string) (files []string) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		// Continue to helpful error on len(files) == 0 below.
	} else if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".txtar") || strings.HasSuffix(name, ".txt") {
			files = append(files, filepath.Join(dir, name))
		}
	}
	if len(files) == 0 {
		t.Fatalf("no txtar nor txt scripts found in dir %s", dir)
	}
	slices.Sort(files)
	return files
}
