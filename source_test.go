package gofastrplugins

import (
	"fmt"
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

func checkPluginTestSprawl(root string) ([]string, error) {
	const (
		maxPerPkg         = 4
		smallLines        = 150
		mergeableSum      = 600
		maxRepoTests      = 50
		maxTestProdBps    = 6000
		maxProdCommentBps = 300
		maxTestCommentBps = 100
	)
	osSuffix := regexp.MustCompile(`_(linux|darwin|windows|unix|amd64|arm64|wasm)_test\.go$`)
	pkgDecl := regexp.MustCompile(`(?m)^package\s+(\w+)`)
	directive := regexp.MustCompile(`^//(go:|gofastr:|nolint|line |export | ?\+build)`)
	type tf struct {
		name  string
		lines int
	}
	pkgCounts := map[string]int{}
	groups := map[string][]tf{}
	prodLines, testLines, totalTestFiles := 0, 0, 0
	prodComments, prodNonBlank, testComments, testNonBlank := 0, 0, 0, 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			n := d.Name()
			if p != root && (strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || n == "node_modules" || n == "vendor" || n == "testdata" || n == "dist") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		head := string(data[:min(len(data), 512)])
		if strings.Contains(head, "Code generated") && strings.Contains(head, "DO NOT EDIT.") {
			return nil
		}
		text := string(data)
		lines := strings.Count(text, "\n")
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++
		}
		comments, nonBlank := 0, 0
		for _, raw := range strings.Split(text, "\n") {
			s := strings.TrimLeft(raw, " \t\r")
			if s == "" {
				continue
			}
			nonBlank++
			if strings.HasPrefix(s, "//") && !directive.MatchString(s) {
				comments++
			}
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			prodLines += lines
			prodComments += comments
			prodNonBlank += nonBlank
			return nil
		}
		testLines += lines
		testComments += comments
		testNonBlank += nonBlank
		totalTestFiles++
		relDir, _ := filepath.Rel(root, filepath.Dir(p))
		relDir = filepath.ToSlash(relDir)
		pkgCounts[relDir]++
		if osSuffix.MatchString(d.Name()) || strings.Contains(head, "//go:build") || strings.Contains(head, "// +build") {
			return nil
		}
		if m := pkgDecl.FindSubmatch(data); m != nil {
			key := relDir + ":" + string(m[1])
			groups[key] = append(groups[key], tf{name: d.Name(), lines: lines})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var errs []string
	for dir, cnt := range pkgCounts {
		if cnt > maxPerPkg {
			errs = append(errs, fmt.Sprintf("%s: has %d *_test.go files (max %d); extend an existing suite", dir, cnt, maxPerPkg))
		}
	}
	for key, fs := range groups {
		if len(fs) < 2 {
			continue
		}
		for i, f := range fs {
			if f.lines >= smallLines {
				continue
			}
			for j, other := range fs {
				if j != i && other.lines+f.lines <= mergeableSum {
					errs = append(errs, key+": small *_test.go "+f.name+" fits inside sibling "+other.name)
					break
				}
			}
		}
	}
	if totalTestFiles > maxRepoTests {
		errs = append(errs, "repo exceeds total *_test.go ceiling")
	}
	if prodLines >= 1000 && testLines*10000/prodLines > maxTestProdBps {
		errs = append(errs, "repo test/prod line ratio exceeds 60% ceiling")
	}
	if prodNonBlank >= 1000 && prodComments*10000/prodNonBlank > maxProdCommentBps {
		errs = append(errs, "repo prod comment ratio exceeds 3.0% ceiling")
	}
	if testNonBlank >= 1000 && testComments*10000/testNonBlank > maxTestCommentBps {
		errs = append(errs, "repo test comment ratio exceeds 1.0% ceiling")
	}
	return errs, nil
}

func TestTestFileSprawlAndRatioStaysUnderCeiling(t *testing.T) {
	errs, err := checkPluginTestSprawl(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range errs {
		t.Error(msg)
	}
}

func TestCheckPluginTestSprawlRejectsViolations(t *testing.T) {
	root := t.TempDir()
	body := "package p\n" + strings.Repeat("var _ = 1\n", 180)
	for _, name := range []string{"a_test.go", "b_test.go", "c_test.go", "d_test.go", "e_test.go"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if errs, err := checkPluginTestSprawl(root); err != nil || len(errs) == 0 {
		t.Fatalf("expected excess-file finding, got errs=%v err=%v", errs, err)
	}
	small := t.TempDir()
	for _, name := range []string{"one_test.go", "two_test.go"} {
		if err := os.WriteFile(filepath.Join(small, name), []byte("package p\nvar _ = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if errs, err := checkPluginTestSprawl(small); err != nil || len(errs) == 0 {
		t.Fatalf("expected small-sibling finding, got errs=%v err=%v", errs, err)
	}
}
