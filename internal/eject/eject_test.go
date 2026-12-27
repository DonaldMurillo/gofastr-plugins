package eject

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	gofastrplugins "github.com/DonaldMurillo/gofastr-plugins"
	"github.com/DonaldMurillo/gofastr-plugins/internal/registry"
)

const (
	edplugPluginGo = `package edplug

import (
	"github.com/DonaldMurillo/gofastr-plugins/edplug/ssr"
	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const Name = "edplug"

var _ = ssr.Render
var _ = pluginhost.Manifest{}
`
	ssrRenderGo = "package ssr\n\nfunc Render() string { return \"\" }\n"
	adapterJS   = "// edplug host adapter\nwindow.__gofastrPluginHost = window.__gofastrPluginHost || {};\n"
)

func fakeFS() fstest.MapFS {
	return fstest.MapFS{
		"edplug/plugin.go":       {Data: []byte(edplugPluginGo)},
		"edplug/doc.go":          {Data: []byte("package edplug\n")},
		"edplug/plugin_test.go":  {Data: []byte("package edplug\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n")},
		"edplug/ssr/render.go":   {Data: []byte(ssrRenderGo)},
		"edplug/assets/app.html": {Data: []byte("<!doctype html><html><body></body></html>")},
		"edplug/assets/app.js":   {Data: []byte("console.log('edplug');")},
		"edplug/host/adapter.js": {Data: []byte(adapterJS)},
		"edplug/js/build.mjs":    {Data: []byte("export default {};")},
		"edplug/js/package.json": {Data: []byte(`{"name":"edplug"}`)},
		"edplug/js/src/app.ts":   {Data: []byte("export function app() {}")},
	}
}

func edplugPlugin() registry.Plugin {
	return registry.Plugin{Name: "edplug", ModulePath: SourceModulePath + "/edplug", Version: "0.1.0"}
}

func testOpts(t *testing.T) Options {
	t.Helper()
	return Options{Plugin: "edplug", ProjectRoot: t.TempDir(), DestModule: "ejecttest", DestDir: "internal/plugins", WithJS: true}
}

func mustPlan(t *testing.T, src fstest.MapFS, p registry.Plugin, o Options, lock *Lock) *Plan {
	t.Helper()
	plan, err := BuildPlan(src, p, o, lock)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	return plan
}

func findFile(t *testing.T, plan *Plan, rel string) File {
	t.Helper()
	if i := slices.IndexFunc(plan.Files, func(f File) bool { return f.Rel == rel }); i >= 0 {
		return plan.Files[i]
	}
	t.Fatalf("plan missing file %s", rel)
	return File{}
}

func hasFile(plan *Plan, rel string) bool {
	return slices.ContainsFunc(plan.Files, func(f File) bool { return f.Rel == rel })
}

func TestRewriteImports(t *testing.T) {
	plan := mustPlan(t, fakeFS(), edplugPlugin(), testOpts(t), &Lock{Plugins: map[string]*LockPlugin{}})
	got := string(findFile(t, plan, "internal/plugins/edplug/plugin.go").Content)
	if strings.Contains(got, SourceModulePath) ||
		!strings.Contains(got, `"github.com/DonaldMurillo/gofastr/framework/pluginhost"`) ||
		!strings.Contains(got, `"ejecttest/internal/plugins/edplug/ssr"`) {
		t.Fatalf("bad rewritten plugin.go:\n%s", got)
	}
	ssr := string(findFile(t, plan, "internal/plugins/edplug/ssr/render.go").Content)
	if strings.Contains(ssr, SourceModulePath) || !strings.Contains(ssr, "func Render() string") {
		t.Fatalf("bad ssr/render.go:\n%s", ssr)
	}
}

func TestFilters(t *testing.T) {
	o := testOpts(t)
	o.WithJS = false
	plan := mustPlan(t, fakeFS(), edplugPlugin(), o, &Lock{Plugins: map[string]*LockPlugin{}})
	if !hasFile(plan, "internal/plugins/edplug/plugin.go") || !hasFile(plan, "internal/plugins/edplug/assets/app.js") ||
		hasFile(plan, "internal/plugins/edplug/plugin_test.go") || hasFile(plan, "internal/plugins/edplug/js/src/app.ts") {
		t.Error("default filter mismatch")
	}
	o2 := testOpts(t)
	o2.WithTests = true
	plan2 := mustPlan(t, fakeFS(), edplugPlugin(), o2, &Lock{Plugins: map[string]*LockPlugin{}})
	if !hasFile(plan2, "internal/plugins/edplug/plugin_test.go") || !hasFile(plan2, "internal/plugins/edplug/js/src/app.ts") {
		t.Error("with_tests_and_js filter mismatch")
	}
}

func TestStatusCreate(t *testing.T) {
	plan := mustPlan(t, fakeFS(), edplugPlugin(), testOpts(t), &Lock{Plugins: map[string]*LockPlugin{}})
	for _, f := range plan.Files {
		if f.Status != StatusCreate {
			t.Errorf("%s: want create, got %s", f.Rel, f.Status)
		}
	}
}

func TestApplyThenUnchanged(t *testing.T) {
	o, src, p, lock := testOpts(t), fakeFS(), edplugPlugin(), &Lock{Plugins: map[string]*LockPlugin{}}
	if err := mustPlan(t, src, p, o, lock).Apply(o, lock, "v0.3.0"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, f := range mustPlan(t, src, p, o, lock).Files {
		if f.Status != StatusUnchanged {
			t.Errorf("%s: want unchanged, got %s", f.Rel, f.Status)
		}
	}
}

func TestConflictOnLocalEdit(t *testing.T) {
	o, src, p, lock := testOpts(t), fakeFS(), edplugPlugin(), &Lock{Plugins: map[string]*LockPlugin{}}
	if err := mustPlan(t, src, p, o, lock).Apply(o, lock, "v0.3.0"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	edited := filepath.Join(o.ProjectRoot, "internal/plugins/edplug/host/adapter.js")
	if err := os.WriteFile(edited, []byte("// MY EDIT\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan2 := mustPlan(t, src, p, o, lock)
	if findFile(t, plan2, "internal/plugins/edplug/host/adapter.js").Status != StatusConflict {
		t.Fatal("expected StatusConflict after local edit")
	}
	if err := plan2.Apply(o, lock, "v0.3.0"); err == nil {
		t.Fatal("Apply succeeded without --force on conflict")
	}
	o.Force = true
	if err := plan2.Apply(o, lock, "v0.3.0"); err != nil {
		t.Fatalf("Apply with --force: %v", err)
	}
	if got, _ := os.ReadFile(edited); strings.Contains(string(got), "MY EDIT") {
		t.Error("--force did not overwrite local edit")
	}
}

func TestUntrackedFileConflicts(t *testing.T) {
	o := testOpts(t)
	target := filepath.Join(o.ProjectRoot, "internal/plugins/edplug/plugin.go")
	_ = os.MkdirAll(filepath.Dir(target), 0o755)
	_ = os.WriteFile(target, []byte("package edplug\n// hand-written\n"), 0o644)
	plan := mustPlan(t, fakeFS(), edplugPlugin(), o, &Lock{Plugins: map[string]*LockPlugin{}})
	if findFile(t, plan, "internal/plugins/edplug/plugin.go").Status != StatusConflict {
		t.Error("expected StatusConflict for untracked file")
	}
}

func TestLockRoundTrip(t *testing.T) {
	o, src, p, lock := testOpts(t), fakeFS(), edplugPlugin(), &Lock{Plugins: map[string]*LockPlugin{}}
	plan := mustPlan(t, src, p, o, lock)
	if err := plan.Apply(o, lock, "v0.3.0"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	reloaded, err := LoadLock(filepath.Join(o.ProjectRoot, LockFileName))
	if err != nil {
		t.Fatalf("LoadLock: %v", err)
	}
	lp := reloaded.Plugins["edplug"]
	if lp == nil || lp.EjectedFrom != "v0.3.0" || lp.Dir != "internal/plugins/edplug" || !lp.WithJS || lp.WithTests {
		t.Fatalf("unexpected lock plugin: %+v", lp)
	}
	for _, f := range plan.Files {
		h := lp.Files[f.Rel]
		if h == nil || h.Upstream != sha256hex(f.Upstream) || h.Vendored != sha256hex(f.Content) {
			t.Errorf("%s: hash mismatch in lock: %+v", f.Rel, h)
		}
	}
}

func TestDriftClassification(t *testing.T) {
	o, src, p, lock := testOpts(t), fakeFS(), edplugPlugin(), &Lock{Plugins: map[string]*LockPlugin{}}
	if err := mustPlan(t, src, p, o, lock).Apply(o, lock, "v0.3.0"); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	const rel = "internal/plugins/edplug/host/adapter.js"
	adapterPath := filepath.Join(o.ProjectRoot, rel)
	check := func(fsys fstest.MapFS, want Drift, wantDiff bool) {
		t.Helper()
		entries, err := Compare(fsys, p, o, lock)
		if err != nil {
			t.Fatalf("Compare: %v", err)
		}
		i := slices.IndexFunc(entries, func(e DriftEntry) bool { return e.Rel == rel })
		if i < 0 || entries[i].Drift != want || (wantDiff && entries[i].Diff == "") {
			t.Fatalf("Compare want %s (diff=%v), got %+v", want, wantDiff, entries)
		}
	}
	check(src, DriftNone, false)
	_ = os.WriteFile(adapterPath, []byte("// local edit\n"), 0o644)
	check(src, DriftLocal, true)
	_ = os.WriteFile(adapterPath, []byte(adapterJS), 0o644)
	srcUp := fakeFS()
	srcUp["edplug/host/adapter.js"].Data = []byte("// upstream changed adapter\n")
	check(srcUp, DriftUpstream, false)
	_ = os.WriteFile(adapterPath, []byte("// local edit on top of upstream change\n"), 0o644)
	check(srcUp, DriftBoth, false)
	_ = os.Remove(adapterPath)
	check(fakeFS(), DriftMissing, false)
}

func TestNoGofastrPluginsSurvives(t *testing.T) {
	crossFS := fstest.MapFS{
		"cross/plugin.go": {Data: []byte("package cross\nimport (\n\t\"github.com/DonaldMurillo/gofastr-plugins/mermaid\"\n\t\"github.com/DonaldMurillo/gofastr-plugins/pluginhost\"\n)\nvar _ = mermaid.Name\nvar _ = pluginhost.Manifest{}\n")},
	}
	p := registry.Plugin{Name: "cross", ModulePath: SourceModulePath + "/cross", Version: "0.1.0"}
	if _, err := BuildPlan(crossFS, p, testOpts(t), &Lock{Plugins: map[string]*LockPlugin{}}); err == nil || !strings.Contains(err.Error(), "still references") {
		t.Fatalf("expected still references error, got %v", err)
	}
}

func TestUnifiedDiff(t *testing.T) {
	if got := unifiedDiff([]byte("a\nb\n"), []byte("a\nb\n"), "f (a)", "f (b)"); got != "" {
		t.Errorf("identical input should produce empty diff, got %q", got)
	}
	if got := unifiedDiff([]byte("a\nb\nc\n"), []byte("a\nB\nc\n"), "f (a)", "f (b)"); !strings.Contains(got, "-b") || !strings.Contains(got, "+B") || !strings.Contains(got, "@@") {
		t.Errorf("unexpected diff:\n%s", got)
	}
}

func TestSrcDirOfGeomap(t *testing.T) {
	if got, err := srcDirOf(SourceModulePath + "/geomap"); err != nil || got != "geomap" {
		t.Fatalf("srcDirOf=(%q, %v) want geomap", got, err)
	}
}

func TestLoadMissingLockReturnsEmpty(t *testing.T) {
	lock, err := LoadLock(filepath.Join(t.TempDir(), LockFileName))
	if err != nil || lock.Plugins == nil {
		t.Fatalf("LoadLock missing: lock=%+v err=%v", lock, err)
	}
}

func TestWriteFileAtomicShellScriptExecutable(t *testing.T) {
	o := testOpts(t)
	f := File{Rel: "internal/plugins/speech/scripts/fetch-runtime.sh", Content: []byte("#!/usr/bin/env sh\necho ok\n")}
	if err := writeFileAtomic(o, f); err != nil {
		t.Fatalf("writeFileAtomic: %v", err)
	}
	info, err := os.Stat(filepath.Join(o.ProjectRoot, filepath.FromSlash(f.Rel)))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if os.PathSeparator == '/' && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable mode, got %o", info.Mode().Perm())
	}
}

func TestRewriteDoesNotSwallowNameSharingSiblings(t *testing.T) {
	src := []byte(`package richtext

import (
	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr-plugins/richtext/ssr"
	"github.com/DonaldMurillo/gofastr-plugins/richtext2"
	"github.com/DonaldMurillo/gofastr-plugins/richtextlite/deep"
)

var _ = pluginhost.DefaultSandbox
var _ = ssr.Render
var _ = richtext2.X
var _ = deep.Y
`)
	got, err := rewriteGo(src, "richtext", "app/internal/plugins/richtext", "richtext/plugin.go")
	if err != nil {
		t.Fatalf("rewriteGo: %v", err)
	}
	out := string(got)
	for _, want := range []string{
		`"app/internal/plugins/richtext/ssr"`,
		`"github.com/DonaldMurillo/gofastr/framework/pluginhost"`,
		`"github.com/DonaldMurillo/gofastr-plugins/richtext2"`,
		`"github.com/DonaldMurillo/gofastr-plugins/richtextlite/deep"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
	if err := ensureNoGofastrPluginsRefs([]File{{Src: "richtext/plugin.go", Rel: "x/plugin.go", Content: got}}); err == nil || !strings.Contains(err.Error(), "x/plugin.go") {
		t.Fatalf("expected guard error naming x/plugin.go, got %v", err)
	}
}

func TestEjectEveryPluginBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping eject integration build under -short")
	}
	if os.Getenv("GOFASTR_EJECT_BUILD") == "" {
		t.Skip("set GOFASTR_EJECT_BUILD=1 to run the eject build canary")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go tool not in PATH")
	}
	gofastrVersion := gofastrplugins.GoFastrVersion
	if gofastrVersion == "" {
		t.Fatal("embedded go.mod did not yield a gofastr version")
	}
	goSum, err := os.ReadFile(filepath.Join("..", "..", "go.sum"))
	if err != nil {
		t.Fatalf("reading repo go.sum: %v", err)
	}
	tmp := t.TempDir()
	goMod := "module ejecttest\n\ngo 1.26.6\n\nrequire github.com/DonaldMurillo/gofastr " + gofastrVersion + "\n"
	if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "go.sum"), goSum, 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := registry.ParseIndex(gofastrplugins.RegistryJSON())
	if err != nil {
		t.Fatalf("parsing embedded registry: %v", err)
	}
	lock := &Lock{Plugins: map[string]*LockPlugin{}}
	o := Options{ProjectRoot: tmp, DestModule: "ejecttest", DestDir: "internal/plugins", WithJS: true}
	for _, p := range idx.Plugins {
		o.Plugin = p.Name
		plan, err := BuildPlan(gofastrplugins.Source(), p, o, lock)
		if err != nil {
			t.Fatalf("BuildPlan(%s): %v", p.Name, err)
		}
		if err := plan.Apply(o, lock, "v0.3.0"); err != nil {
			t.Fatalf("Apply(%s): %v", p.Name, err)
		}
	}
	build := exec.Command("go", "build", "./...")
	build.Dir = tmp
	build.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build ./... failed:\n%s\n%v", out, err)
	}
	gotMod, err := os.ReadFile(filepath.Join(tmp, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(gotMod), "\n") {
		if l := strings.TrimSpace(line); !strings.HasPrefix(l, "//") && strings.Contains(l, "gofastr-plugins") {
			t.Errorf("temp go.mod references gofastr-plugins: %s", line)
		}
	}
}
