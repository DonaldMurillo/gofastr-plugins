package registry

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	repoRoot               = "../.."
	isolationSandboxOpaque = "sandbox-iframe-opaque"
	isolationTrustedHost   = "trusted-host-page"
)

func indexPath() string { return filepath.Join(repoRoot, "plugins.json") }

func mustLoad(t *testing.T) Index {
	t.Helper()
	idx, err := load(indexPath())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return idx
}

func TestIndexParses(t *testing.T) {
	idx := mustLoad(t)
	if idx.RegistryVersion == "" || idx.Framework.ModulePath != "github.com/DonaldMurillo/gofastr" || len(idx.Plugins) == 0 {
		t.Fatalf("unexpected index header: %+v", idx)
	}
}

func TestPluginRowsAreComplete(t *testing.T) {
	for _, p := range mustLoad(t).Plugins {
		t.Run(p.Name, func(t *testing.T) {
			for _, f := range []struct{ name, val string }{
				{"name", p.Name}, {"modulePath", p.ModulePath}, {"version", p.Version},
				{"description", p.Description}, {"isolation", p.Isolation},
				{"frameworkCompat", p.FrameworkCompat}, {"routePrefix", p.RoutePrefix}, {"docs", p.Docs},
			} {
				if strings.TrimSpace(f.val) == "" {
					t.Errorf("%s is empty", f.name)
				}
			}
			if len(p.Capabilities) == 0 {
				t.Error("capabilities is empty")
			}
			for _, c := range p.OptionalCapabilities {
				if strings.TrimSpace(c) == "" || slices.Contains(p.Capabilities, c) {
					t.Errorf("invalid optional capability %q", c)
				}
			}
			if p.Isolation == isolationSandboxOpaque {
				if strings.TrimSpace(p.Entry) == "" || strings.TrimSpace(p.Schema) == "" || len(p.Sandbox) == 0 || !strings.HasPrefix(p.Entry, p.RoutePrefix) {
					t.Errorf("incomplete sandboxed row: entry=%q schema=%q sandbox=%v prefix=%q", p.Entry, p.Schema, p.Sandbox, p.RoutePrefix)
				}
			}
		})
	}
}

func TestIsolationInvariantsPerCategory(t *testing.T) {
	for _, p := range mustLoad(t).Plugins {
		switch p.Isolation {
		case isolationSandboxOpaque:
			if slices.Contains(p.Sandbox, "allow-same-origin") || p.Trusted {
				t.Errorf("sandboxed plugin %q violates opaque invariant (sandbox=%v trusted=%v)", p.Name, p.Sandbox, p.Trusted)
			}
		case isolationTrustedHost:
			if !p.Trusted || len(p.Sandbox) != 0 {
				t.Errorf("trusted plugin %q violates trusted invariant (trusted=%v sandbox=%v)", p.Name, p.Trusted, p.Sandbox)
			}
		default:
			t.Errorf("plugin %q has unknown isolation %q", p.Name, p.Isolation)
		}
	}
}

func TestIndexIsPlainValidJSON(t *testing.T) {
	src, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatalf("reading index: %v", err)
	}
	if s := string(src); !strings.HasSuffix(s, "\n") || (strings.Contains(s, "//") && !strings.Contains(s, "://")) {
		t.Error("index must end with newline and contain no // comments")
	}
}

func TestIndexInGitCarriesNoReleaseStamp(t *testing.T) {
	if r := mustLoad(t).Release; r != nil {
		t.Errorf("plugins.json in git has a release stamp: %+v", r)
	}
}

func TestStampedIndexParses(t *testing.T) {
	src, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatalf("reading index: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(src, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	raw["release"] = map[string]string{
		"tag": "v0.1.0", "commit": "0123456789abcdef0123456789abcdef01234567",
		"published": "2026-07-16T12:00:00Z", "source": "https://github.com/DonaldMurillo/gofastr-plugins",
	}
	stamped, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	path := filepath.Join(t.TempDir(), "plugins.json")
	if err := os.WriteFile(path, stamped, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	idx, err := load(path)
	if err != nil || idx.Release == nil || idx.Release.Tag != "v0.1.0" || len(idx.Plugins) == 0 {
		t.Fatalf("stamped load failed: idx=%+v err=%v", idx, err)
	}
}

var (
	nameConstRe        = regexp.MustCompile(`(?m)^\s*Name\s*=\s*"([^"]+)"`)
	routePrefixConstRe = regexp.MustCompile(`(?m)^\s*RoutePrefix\s*=\s*"([^"]+)"`)
)

func scanRepoPlugins(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(repoRoot)
	if err != nil {
		t.Fatalf("reading repo root: %v", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		src, err := os.ReadFile(filepath.Join(repoRoot, e.Name(), "plugin.go"))
		if err != nil {
			continue
		}
		if name, route := nameConstRe.FindSubmatch(src), routePrefixConstRe.FindSubmatch(src); name != nil && route != nil {
			out[string(name[1])] = string(route[1])
		}
	}
	return out
}

func TestIndexCoversEveryPluginInRepo(t *testing.T) {
	repo := scanRepoPlugins(t)
	if len(repo) == 0 {
		t.Fatal("found no plugin packages")
	}
	found := slices.Collect(maps.Keys(repo))
	var listed []string
	for _, p := range mustLoad(t).Plugins {
		listed = append(listed, p.Name)
	}
	slices.Sort(found)
	slices.Sort(listed)
	if !slices.Equal(found, listed) {
		t.Fatalf("registry rows %v do not match plugin packages %v", listed, found)
	}
}

func TestIndexRoutePrefixMatchesPluginConst(t *testing.T) {
	repo := scanRepoPlugins(t)
	for _, p := range mustLoad(t).Plugins {
		if want, ok := repo[p.Name]; ok && p.RoutePrefix != want {
			t.Errorf("%s: registry routePrefix = %q, package const = %q", p.Name, p.RoutePrefix, want)
		}
	}
}
