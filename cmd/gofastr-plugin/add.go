package main

import (
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	gofastrplugins "github.com/DonaldMurillo/gofastr-plugins"
	"github.com/DonaldMurillo/gofastr-plugins/internal/eject"
	"github.com/DonaldMurillo/gofastr-plugins/internal/registry"
)

func cmdAdd(args []string) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	dirFlag := fs.String("dir", "", "parent dir for vendored plugins (default \"internal/plugins\", or the lock's value)")
	moduleFlag := fs.String("module", "", "consumer module path (default: read from the nearest go.mod)")
	withTests := fs.Bool("with-tests", false, "also vendor the plugin's *_test.go files (pulls chromedp into your go.mod)")
	noJS := fs.Bool("no-js", false, "skip the TypeScript sources; take only the prebuilt bundle")
	force := fs.Bool("force", false, "overwrite files you have edited since ejecting")
	dryRun := fs.Bool("dry-run", false, "print the plan, write nothing")
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, "usage: gofastr-plugin add <plugin>... [flags]\n\n"+
			"  vendor one or more plugins into this repo.\n\n"+
			"  --dir DIR         parent dir for vendored plugins\n"+
			"  --module PATH     consumer module path (default: nearest go.mod)\n"+
			"  --with-tests      also vendor *_test.go (pulls chromedp into go.mod)\n"+
			"  --no-js           skip TypeScript sources; take only the bundle\n"+
			"  --force           overwrite files you have edited\n"+
			"  --dry-run         print the plan, write nothing\n")
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	if len(fs.Args()) == 0 {
		fmt.Fprintln(os.Stderr, "gofastr-plugin add: specify at least one plugin (see `gofastr-plugin list`)")
		return 2
	}
	root, modFromGoMod, err := projectRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofastr-plugin: %v\n", err)
		return 1
	}
	lock, err := eject.LoadLock(filepath.Join(root, eject.LockFileName))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofastr-plugin: %v\n", err)
		return 1
	}
	byName, err := loadRegistryMap()
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofastr-plugin: parsing embedded registry: %v\n", err)
		return 1
	}
	for _, name := range fs.Args() {
		if _, ok := byName[name]; !ok {
			fmt.Fprintf(os.Stderr, "gofastr-plugin: unknown plugin %q (run `gofastr-plugin list`)\n", name)
			return 1
		}
	}

	cliVer := cliVersion()
	o := eject.Options{
		ProjectRoot: root,
		DestModule:  pickString(*moduleFlag, modFromGoMod),
		DestDir:     pickString(*dirFlag, lock.Dir, "internal/plugins"),
		WithTests:   *withTests,
		WithJS:      !*noJS,
		Force:       *force,
	}
	exit := 0
	for _, name := range fs.Args() {
		p := byName[name]
		o.Plugin = name
		plan, err := eject.BuildPlan(gofastrplugins.Source(), p, o, lock)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gofastr-plugin: %s: %v\n", name, err)
			exit = 1
			continue
		}
		if *dryRun {
			printPlan(name, plan)
			continue
		}
		if err := plan.Apply(o, lock, cliVer); err != nil {
			fmt.Fprintf(os.Stderr, "gofastr-plugin: %s: %v\n", name, err)
			exit = 1
			continue
		}
		printApplied(name, plan, p, o, cliVer)
	}
	if !*dryRun && exit == 0 {
		fmt.Println("\nThis code is yours now; nothing you just wrote depends on gofastr-plugins.")
	}
	return exit
}

func printPlan(name string, plan *eject.Plan) {
	s := "s"
	if len(plan.Files) == 1 {
		s = ""
	}
	fmt.Printf("%s  →  %s  (%d file%s)\n", name, plan.Dir, len(plan.Files), s)
	for _, f := range plan.Files {
		fmt.Printf("    %-10s  %s\n", f.Status, f.Rel)
	}
	fmt.Println()
}

func printApplied(name string, plan *eject.Plan, p registry.Plugin, o eject.Options, cliVer string) {
	pkgDir := strings.TrimPrefix(p.ModulePath, gofastrplugins.ModulePath+"/")
	destImport := path.Join(o.DestModule, o.DestDir, pkgDir)
	var created, updated, unchanged int
	for _, f := range plan.Files {
		switch f.Status {
		case eject.StatusCreate:
			created++
		case eject.StatusUpdate, eject.StatusConflict:
			updated++
		case eject.StatusUnchanged:
			unchanged++
		}
	}
	fmt.Printf("ejected %s  →  %s  (%d created, %d updated, %d unchanged)\n", name, plan.Dir, created, updated, unchanged)

	g := guidanceFor(name, pkgDir, plan.Dir, destImport, cliVer, p.Docs)
	fmt.Println("  mount:")
	for _, line := range strings.Split(g.snippet, "\n") {
		if line == "" {
			fmt.Println()
		} else {
			fmt.Printf("    %s\n", line)
		}
	}
	if g.note != "" {
		fmt.Printf("  note: %s\n", g.note)
	}
	fmt.Println("  install (yours to run — this command does not):")
	if gv := gofastrplugins.GoVersion; gv != "" {
		fmt.Printf("    # go.mod needs: go %s or newer\n", gv)
	}
	if v := gofastrplugins.GoFastrVersion; v != "" {
		fmt.Printf("    go get github.com/DonaldMurillo/gofastr@%s\n", v)
	}
	fmt.Println("    go mod tidy")
	jsPkg := path.Join(plan.Dir, "js", "package.json")
	if o.WithJS && slices.ContainsFunc(plan.Files, func(f eject.File) bool { return f.Rel == jsPkg }) {
		fmt.Printf("    cd %s/js && npm ci   # only if you want to rebuild the bundle\n", plan.Dir)
	}
	if g.docsURL != "" {
		fmt.Printf("  docs: %s\n", g.docsURL)
	}
}

func pickString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
