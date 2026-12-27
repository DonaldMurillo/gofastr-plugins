package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLINeverRunsAProcess(t *testing.T) {
	banned := []string{"exec.Command", "exec.CommandContext", "os.StartProcess", "syscall.Exec", "syscall.ForkExec"}
	for _, root := range []string{".", filepath.Join("..", "..", "internal", "eject")} {
		if err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, b := range banned {
				if strings.Contains(string(src), b) {
					t.Errorf("%s calls %s: eject CLI must not start processes", path, b)
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("walking %s: %v", root, err)
		}
	}
}
