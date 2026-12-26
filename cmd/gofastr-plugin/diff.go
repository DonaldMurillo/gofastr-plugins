package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	gofastrplugins "github.com/DonaldMurillo/gofastr-plugins"
	"github.com/DonaldMurillo/gofastr-plugins/internal/eject"
)

func cmdDiff(args []string) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, "usage: gofastr-plugin diff [<plugin>]\n\n"+
			"  show how vendored files drifted from upstream, or from your last eject.\n"+
			"  exits 1 when there is drift, 0 otherwise.\n")
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	root, module, err := projectRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofastr-plugin: %v\n", err)
		return 1
	}
	lock, err := eject.LoadLock(filepath.Join(root, eject.LockFileName))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofastr-plugin: %v\n", err)
		return 1
	}
	if len(lock.Plugins) == 0 {
		fmt.Println("nothing vendored yet (no plugins in the lock)")
		return 0
	}

	var targets []string
	if fs.NArg() > 0 {
		name := fs.Arg(0)
		if _, ok := lock.Plugins[name]; !ok {
			fmt.Fprintf(os.Stderr, "gofastr-plugin: %q is not vendored (not in %s)\n", name, eject.LockFileName)
			return 1
		}
		targets = []string{name}
	} else {
		for name, lp := range lock.Plugins {
			if lp != nil && len(lp.Files) > 0 {
				targets = append(targets, name)
			}
		}
	}

	byName, err := loadRegistryMap()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofastr-plugin: parsing embedded registry: %v\n", err)
		return 1
	}

	anyDrift := false
	for _, name := range targets {
		p, ok := byName[name]
		if !ok {
			fmt.Fprintf(os.Stderr, "gofastr-plugin: %q is vendored but no longer in the registry; cannot diff\n", name)
			anyDrift = true
			continue
		}
		lp := lock.Plugins[name]
		dir := filepath.Dir(lp.Dir)
		if dir == "." {
			dir = ""
		}
		o := eject.Options{Plugin: name, ProjectRoot: root, DestModule: module, DestDir: dir, WithTests: lp.WithTests, WithJS: lp.WithJS}
		entries, err := eject.Compare(gofastrplugins.Source(), p, o, lock)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gofastr-plugin: diff %s: %v\n", name, err)
			return 1
		}
		if printDiff(name, entries) {
			anyDrift = true
		}
	}
	if anyDrift {
		return 1
	}
	fmt.Println("no drift")
	return 0
}

func printDiff(name string, entries []eject.DriftEntry) bool {
	drifted := false
	for _, e := range entries {
		if e.Drift == eject.DriftNone {
			continue
		}
		drifted = true
		fmt.Printf("  %-16s  %s  %s\n", name, e.Drift, e.Rel)
		if e.Diff != "" {
			for _, line := range strings.Split(strings.TrimSuffix(e.Diff, "\n"), "\n") {
				fmt.Printf("    %s\n", line)
			}
		}
	}
	return drifted
}
