package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// npm ci replaces node_modules. Keep the lock outside that tree so concurrent
// invocations agree on the same file, including after an interrupted install.
func lockDependencyInstall(ctx context.Context, dir string) (*os.File, error) {
	canonical, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	canonical, err = filepath.EvalSymlinks(canonical)
	if err != nil {
		return nil, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	root := filepath.Join(cache, "gofastr-spa", "dependency-locks")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%x.lock", sha256.Sum256([]byte(canonical)))
	file, err := os.OpenFile(filepath.Join(root, key), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		locked, err := tryInstallLock(file)
		if err != nil {
			file.Close()
			return nil, err
		}
		if locked {
			return file, nil
		}
		select {
		case <-ctx.Done():
			file.Close()
			return nil, ctx.Err()
		case <-tick.C:
		}
	}
}
