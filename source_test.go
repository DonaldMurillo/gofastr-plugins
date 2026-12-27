package gofastrplugins

import (
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/internal/registry"
)

func TestSourceCoversRegistryAndStaysSlim(t *testing.T) {
	src := Source()
	var nodeModulesHits []string
	var totalBytes int64
	if err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(p, "node_modules") {
			nodeModulesHits = append(nodeModulesHits, p)
		}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				totalBytes += info.Size()
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("walking embedded source: %v", err)
	}
	if len(nodeModulesHits) > 0 {
		t.Fatalf("embedded source contains node_modules: %v", nodeModulesHits)
	}
	idx, err := registry.ParseIndex(RegistryJSON())
	if err != nil {
		t.Fatalf("parsing embedded registry: %v", err)
	}
	for _, p := range idx.Plugins {
		dir, ok := strings.CutPrefix(p.ModulePath, ModulePath+"/")
		if !ok {
			t.Errorf("%s: modulePath %q does not sit under %s", p.Name, p.ModulePath, ModulePath)
			continue
		}
		if _, err := fs.Stat(src, path.Join(dir, "plugin.go")); err != nil {
			t.Errorf("%s: missing %s/plugin.go: %v", p.Name, dir, err)
		}
		if entries, err := fs.ReadDir(src, path.Join(dir, "assets")); err != nil || len(entries) == 0 {
			t.Errorf("%s: missing or empty %s/assets/ (err=%v)", p.Name, dir, err)
		}
	}
	const sizeBudget = 20 << 20
	if totalBytes >= sizeBudget {
		t.Errorf("embedded source is %d bytes (>=%d MB budget)", totalBytes, sizeBudget>>20)
	}
}

func TestSourceEmbedsEveryTrackedJSSubdir(t *testing.T) {
	tracked, err := exec.Command("git", "ls-files", "-z").Output()
	if err != nil {
		t.Skipf("git ls-files unavailable: %v", err)
	}
	idx, err := registry.ParseIndex(RegistryJSON())
	if err != nil {
		t.Fatalf("parsing embedded registry: %v", err)
	}
	pluginDirs := map[string]bool{}
	for _, p := range idx.Plugins {
		if dir, ok := strings.CutPrefix(p.ModulePath, ModulePath+"/"); ok {
			pluginDirs[dir] = true
		}
	}
	src, seen := Source(), map[string]bool{}
	for _, f := range strings.Split(string(tracked), "\x00") {
		parts := strings.Split(f, "/")
		if len(parts) < 4 || parts[1] != "js" || !pluginDirs[parts[0]] {
			continue
		}
		dir := path.Join(parts[0], "js", parts[2])
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if _, err := fs.Stat(src, dir); err != nil {
			t.Errorf("%s tracked in git but missing from embedded tree: %v", dir, err)
		}
	}
	if len(seen) == 0 {
		t.Fatal("found no tracked <plugin>/js/<subdir> paths")
	}
}

func TestCIBundleMatrixCoversEveryPlugin(t *testing.T) {
	workflow, err := os.ReadFile(filepath.Join(".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("reading ci.yml: %v", err)
	}
	m := regexp.MustCompile(`(?m)^\s*(?:plugin:\s*\[([^\]]*)\]|PLUGINS:\s*"([^"]*)")`).FindSubmatch(workflow)
	if m == nil {
		t.Fatal("no `plugin: [...]` matrix or `PLUGINS: \"...\"` list found in ci.yml; if the bundle job was " +
			"restructured, update this guard to match")
	}
	raw := m[1]
	if len(raw) == 0 {
		raw = m[2]
	}
	inMatrix := map[string]bool{}
	for _, name := range strings.Split(string(raw), ",") {
		if n := strings.TrimSpace(name); n != "" {
			inMatrix[n] = true
		}
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("reading repo root: %v", err)
	}
	checked := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(e.Name(), "js", "package.json")); err != nil {
			continue
		}
		checked++
		if !inMatrix[e.Name()] {
			t.Errorf("%s builds a bundle but is not in ci.yml matrix", e.Name())
		}
	}
	if checked == 0 {
		t.Fatal("found no <plugin>/js/package.json")
	}
}

func TestEveryChromedpAllocatorOverridesHeadlessDefaults(t *testing.T) {
	tracked, err := exec.Command("git", "ls-files", "-z", "*.go").Output()
	if err != nil {
		t.Skipf("git ls-files unavailable: %v", err)
	}
	checked := 0
	for _, f := range strings.Split(string(tracked), "\x00") {
		if f == "" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(src), "NewExecAllocator") {
			continue
		}
		checked++
		body := string(src)
		if !strings.Contains(body, "WSURLReadTimeout") || !strings.Contains(body, "WindowSize") {
			t.Errorf("%s builds chromedp allocator without WSURLReadTimeout and WindowSize", f)
		}
	}
	if checked == 0 {
		t.Fatal("found no chromedp allocators")
	}
}

func TestHostAdaptersDeclareEveryScreamingSnakeConstant(t *testing.T) {
	allowed := map[string]bool{
		"NaN": true, "URL": true, "JSON": true, "DOM": true, "API": true,
		"HTML": true, "CSS": true, "GET": true, "POST": true, "PUT": true,
		"DELETE": true, "OK": true, "UTF": true, "ID": true, "URI": true,
	}
	ident := regexp.MustCompile(`\b[A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+\b`)
	declared := regexp.MustCompile(`\b(?:var|let|const|function)\s+([A-Z][A-Z0-9_]*)\b`)
	stripPatterns := []*regexp.Regexp{
		regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"`),
		regexp.MustCompile(`'(?:[^'\\\n]|\\.)*'`),
		regexp.MustCompile("`(?:[^`\\\\]|\\\\.)*`"),
		regexp.MustCompile(`(?s)/\*.*?\*/`),
		regexp.MustCompile(`//[^\n]*`),
		regexp.MustCompile(`\.[A-Za-z_$][\w$]*`),
	}
	matches, err := filepath.Glob(filepath.Join("*", "host", "*.js"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("globbing adapters: len=%d err=%v", len(matches), err)
	}
	for _, f := range matches {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		body := string(src)
		have := map[string]bool{}
		for _, m := range declared.FindAllStringSubmatch(body, -1) {
			have[m[1]] = true
		}
		stripped := body
		for _, re := range stripPatterns {
			stripped = re.ReplaceAllString(stripped, " ")
		}
		seen := map[string]bool{}
		for _, name := range ident.FindAllString(stripped, -1) {
			if !allowed[name] && !have[name] && !seen[name] {
				seen[name] = true
				t.Errorf("%s uses undeclared %s", f, name)
			}
		}
	}
}

func TestChangelogRecordsEveryShippedPlugin(t *testing.T) {
	log, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatalf("reading CHANGELOG.md: %v", err)
	}
	idx, err := registry.ParseIndex(RegistryJSON())
	if err != nil {
		t.Fatalf("parsing embedded registry: %v", err)
	}
	body := string(log)
	if len(idx.Plugins) == 0 {
		t.Fatal("registry lists no plugins")
	}
	for _, p := range idx.Plugins {
		dir, _ := strings.CutPrefix(p.ModulePath, ModulePath+"/")
		if !strings.Contains(body, p.Name) && (dir == "" || !strings.Contains(body, dir)) {
			t.Errorf("plugin %q missing from CHANGELOG.md", p.Name)
		}
	}
}
