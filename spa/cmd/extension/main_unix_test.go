//go:build unix

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestInstallDependenciesRefreshesChangedLockfile(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"package.json":      "{}",
		"package-lock.json": "version one",
		"npm": `#!/bin/sh
test "$NODE_ENV" = production && test "$1" = ci && test "$2" = --include=dev || exit 10
printf 'install\n' >> installs
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NODE_ENV", "production")
	t.Setenv("PATH", dir)
	for _, step := range []struct{ lock, installs string }{
		{"version one", "install\n"},
		{"version one", "install\n"},
		{"version two", "install\ninstall\n"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte(step.lock), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := installDependencies(context.Background(), dir); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, "installs"))
		if err != nil || string(got) != step.installs {
			t.Fatalf("lock %q: installs %q, %v, want %q", step.lock, got, err, step.installs)
		}
	}
}
