//go:build !unix && !windows

package main

import "os"

func tryInstallLock(*os.File) (bool, error) { return true, nil }
