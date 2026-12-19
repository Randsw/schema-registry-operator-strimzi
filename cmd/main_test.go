/*
Copyright 2025.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWatchNamespace covers the namespace-scoped mode entry point: the
// WATCH_NAMESPACE environment variable selects the namespace the manager
// restricts its cache to; unset, empty or whitespace-only values mean
// cluster-scoped mode (watch all namespaces).
func TestWatchNamespace(t *testing.T) {
	t.Run("unset means cluster-scoped", func(t *testing.T) {
		t.Setenv("WATCH_NAMESPACE", "")
		if got := watchNamespace(); got != "" {
			t.Errorf("expected an empty namespace for cluster-scoped mode, got %q", got)
		}
	})

	t.Run("set value is returned", func(t *testing.T) {
		t.Setenv("WATCH_NAMESPACE", "kafka")
		if got := watchNamespace(); got != "kafka" {
			t.Errorf("expected %q, got %q", "kafka", got)
		}
	})

	t.Run("surrounding whitespace is trimmed", func(t *testing.T) {
		t.Setenv("WATCH_NAMESPACE", " kafka ")
		if got := watchNamespace(); got != "kafka" {
			t.Errorf("expected the trimmed namespace %q, got %q", "kafka", got)
		}
	})
}

// TestCLIHelpAndVersion smokes the built operator binary's user-facing
// --help and --version entry points. These cover the process wiring that only
// runs outside the unit-test process (flag parsing and version exit) without
// starting a manager.
func TestCLIHelpAndVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "manager")
	build := exec.Command("go", "build", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("failed to build manager binary: %v\n%s", err, output)
	}

	versionOut, err := exec.Command(bin, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("--version failed: %v\n%s", err, versionOut)
	}
	if got := strings.TrimSpace(string(versionOut)); got != "dev" {
		t.Errorf("--version output = %q, want %q", got, "dev")
	}

	helpOut, err := exec.Command(bin, "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("--help failed: %v\n%s", err, helpOut)
	}
	for _, flagName := range []string{
		"-metrics-bind-address",
		"-enable-schema-registry-rest",
		"-metrics-secure",
		"-version",
	} {
		if !strings.Contains(string(helpOut), flagName) {
			t.Errorf("--help output does not mention %s:\n%s", flagName, helpOut)
		}
	}
}

// TestManagerCacheOptions covers the cache restriction built from the
// WATCH_NAMESPACE value: an empty namespace must leave the cache
// cluster-wide (zero options), a set namespace must produce exactly one
// DefaultNamespaces entry.
func TestManagerCacheOptions(t *testing.T) {
	t.Run("empty namespace keeps the cache cluster-wide", func(t *testing.T) {
		opts := managerCacheOptions("")
		if len(opts.DefaultNamespaces) != 0 {
			t.Errorf("expected no DefaultNamespaces restriction, got %v", opts.DefaultNamespaces)
		}
	})

	t.Run("namespace restricts the cache to a single entry", func(t *testing.T) {
		opts := managerCacheOptions("kafka")
		if len(opts.DefaultNamespaces) != 1 {
			t.Fatalf("expected exactly one DefaultNamespaces entry, got %v", opts.DefaultNamespaces)
		}
		if _, ok := opts.DefaultNamespaces["kafka"]; !ok {
			t.Errorf("expected the cache restricted to namespace %q, got %v", "kafka", opts.DefaultNamespaces)
		}
	})
}
