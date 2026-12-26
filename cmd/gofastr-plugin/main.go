package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	gofastrplugins "github.com/DonaldMurillo/gofastr-plugins"
	"github.com/DonaldMurillo/gofastr-plugins/internal/eject"
	"github.com/DonaldMurillo/gofastr-plugins/internal/registry"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		printRootHelp(os.Stdout)
		return 0
	}
	switch args[0] {
	case "list":
		return cmdList(args[1:])
	case "add":
		return cmdAdd(args[1:])
	case "diff":
		return cmdDiff(args[1:])
	case "-h", "--help", "help":
		printRootHelp(os.Stdout)
		return 0
	case "-v", "--version":
		fmt.Println(cliVersion())
		return 0
	default:
		fmt.Fprintf(os.Stderr, "gofastr-plugin: unknown command %q\n", args[0])
		printRootHelp(os.Stderr)
		return 2
	}
}

func parseFlags(fs *flag.FlagSet, args []string) (int, bool) {
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0, false
		}
		return 2, false
	}
	return 0, true
}

func loadRegistryMap() (map[string]registry.Plugin, error) {
	idx, err := registry.ParseIndex(gofastrplugins.RegistryJSON())
	if err != nil {
		return nil, err
	}
	byName := make(map[string]registry.Plugin, len(idx.Plugins))
	for _, p := range idx.Plugins {
		byName[p.Name] = p
	}
	return byName, nil
}

func printRootHelp(w *os.File) {
	fmt.Fprint(w, `gofastr-plugin — vendor a GoFastr plugin into your own repo

USAGE
  gofastr-plugin list
  gofastr-plugin add <plugin>... [flags]
  gofastr-plugin diff [<plugin>]

COMMANDS
  list              print every plugin in the embedded registry, marking those
                    already vendored in this repo's lock
  add <plugin>...   copy one or more plugins' source into this repo, rewriting
                    imports so nothing left behind depends on gofastr-plugins
  diff [<plugin>]   show how vendored files have drifted from upstream, or from
                    your last eject (exits 1 when there is drift, 0 otherwise)

FLAGS (add)
  --dir string      parent dir for vendored plugins
                    (default "internal/plugins", or the lock's value if one exists)
  --module string   consumer module path (default: read from the nearest go.mod)
  --with-tests      also vendor the plugin's *_test.go files
                    (pulls chromedp into your go.mod)
  --no-js           skip the TypeScript sources; take only the prebuilt bundle
  --force           overwrite files you have edited since ejecting
  --dry-run         print the plan, write nothing

The CLI embeds the plugin source tree and the curated registry, so it runs
offline. After a successful `+"`add`"+`, nothing you just wrote imports
gofastr-plugins — the code is yours.
`)
}

func cliVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "(devel)"
}

func projectRoot() (string, string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	for dir := cwd; ; {
		gomod := filepath.Join(dir, "go.mod")
		if info, err := os.Stat(gomod); err == nil && !info.IsDir() {
			mod, err := parseModuleLine(gomod)
			if err != nil {
				return "", "", fmt.Errorf("reading %s: %w", gomod, err)
			}
			return dir, mod, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", fmt.Errorf("no go.mod found walking up from %s — gofastr-plugin must run inside a Go module", cwd)
		}
		dir = parent
	}
}

func parseModuleLine(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if mod, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(mod), nil
		}
	}
	return "", fmt.Errorf("no module directive in %s", path)
}

func cmdList(args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprint(os.Stderr, "usage: gofastr-plugin list\n\n  prints every plugin in the embedded registry\n")
	}
	if code, ok := parseFlags(fs, args); !ok {
		return code
	}
	idx, err := registry.ParseIndex(gofastrplugins.RegistryJSON())
	if err != nil {
		fmt.Fprintf(os.Stderr, "gofastr-plugin: parsing embedded registry: %v\n", err)
		return 1
	}
	vendored := map[string]bool{}
	if root, _, err := projectRoot(); err == nil {
		if lock, err := eject.LoadLock(filepath.Join(root, eject.LockFileName)); err == nil {
			for name, lp := range lock.Plugins {
				if lp != nil && len(lp.Files) > 0 {
					vendored[name] = true
				}
			}
		}
	}
	nameW, verW, isoW := 0, 0, 0
	for _, p := range idx.Plugins {
		nameW, verW, isoW = max(nameW, len(p.Name)), max(verW, len(p.Version)), max(isoW, len(p.Isolation))
	}
	for _, p := range idx.Plugins {
		mark := ""
		if vendored[p.Name] {
			mark = " [vendored]"
		}
		fmt.Printf("  %-*s  %-*s  %-*s  %s%s\n", nameW, p.Name, verW, p.Version, isoW, p.Isolation, oneLine(p.Description), mark)
	}
	return 0
}

func oneLine(s string) string {
	for _, sep := range []string{". ", ".\n"} {
		if i := strings.Index(s, sep); i > 0 {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

type guidance struct{ snippet, note, docsURL string }

func guidanceFor(name, pkgDir, planDir, destImport, ejectedFrom, docsPath string) guidance {
	g := guidance{snippet: fmt.Sprintf("import %q\n\napp.RegisterPlugin(%s.New(%s.WithDemoPage()))", destImport, pkgDir, pkgDir)}
	switch name {
	case "richtext":
		g.note = `WithDemoPage serves the editor at "/"; use richtext.WithDemoRoute("/your/path") if your app owns the homepage.`
	case "pdf":
		g.note = "Default mode is view-only. Redaction needs pdf.WithMode(pdf.ModeRedact) AND a pdf.WithExportHandler — ModeRedact refuses to construct without somewhere for the produced bytes to go. The frame's connect-src 'none' cage is enforced by the plugin itself."
	case "map":
		g.note = "Host-page CSP must allow connect-src/img-src https://tiles.openfreemap.org and worker-src blob: for MapLibre to fetch OpenFreeMap tiles and spawn its worker. The plugin runs trusted (host page), not sandboxed."
	case "tour":
		g.note = "Runs trusted in the host page (not sandboxed) so it can spotlight real DOM elements. Register tours server-side with tour.WithTour(id, steps)."
	case "speech":
		g.snippet = fmt.Sprintf("import (\n\t\"os\"\n\n\t%q\n)\n\napp.RegisterPlugin(%s.New(\n\t%s.WithRuntime(os.DirFS(\"./speech-runtime\")),\n\t%s.WithModels(os.DirFS(\"./speech-models\")),\n\t%s.WithDemoPage(),\n))",
			destImport, pkgDir, pkgDir, pkgDir, pkgDir)
		g.note = fmt.Sprintf("Fetch the pinned Whisper runtime and model once via %s/scripts/fetch-runtime.sh and %s/scripts/fetch-model.sh, allow microphone=(self) via framework.WithSecurityHeaders, and ensure your app mounts uihost to serve /__gofastr/* assets.", planDir, planDir)
	}
	if docsPath != "" {
		g.docsURL = fmt.Sprintf("https://github.com/DonaldMurillo/gofastr-plugins/blob/%s/%s", ejectedFrom, strings.TrimPrefix(docsPath, "/"))
	}
	return g
}
