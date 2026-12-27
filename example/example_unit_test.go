package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/datagrid"
	"github.com/DonaldMurillo/gofastr-plugins/internal/registry"
	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

func TestGalleryListsEveryShippedPlugin(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "plugins.json"))
	if err != nil {
		t.Fatalf("reading plugins.json: %v", err)
	}
	idx, err := registry.ParseIndex(raw)
	if err != nil {
		t.Fatalf("parsing plugins.json: %v", err)
	}
	listed := map[string]bool{}
	for _, e := range demoEntries {
		listed[e.Slug], listed[filepath.Base(e.Path)] = true, true
	}
	for _, p := range idx.Plugins {
		if dir := filepath.Base(p.ModulePath); !listed[p.Name] && !listed[dir] {
			t.Errorf("plugin %q (%s) missing from example/shell.go demoEntries", p.Name, dir)
		}
	}
	if len(demoEntries) == 0 {
		t.Fatal("demoEntries is empty")
	}
}

func TestGalleryListsEveryShippedRecipe(t *testing.T) {
	ents, err := os.ReadDir(filepath.Join("..", "recipes"))
	if err != nil {
		t.Fatalf("reading recipes/: %v", err)
	}
	paged, listed := map[string]bool{}, map[string]bool{}
	for _, p := range recipePages {
		paged[p.Slug] = true
	}
	for _, e := range recipeEntries {
		listed[e.Slug], listed[filepath.Base(e.Path)] = true, true
	}
	found := 0
	for _, ent := range ents {
		if !ent.IsDir() {
			continue
		}
		found++
		if slug := ent.Name(); !paged[slug] || !listed[slug] {
			t.Errorf("recipes/%s missing from recipePages (%v) or recipeEntries (%v)", slug, paged[slug], listed[slug])
		}
	}
	if found == 0 {
		t.Error("found no recipe directories")
	}
}

func resetDemoGridExports() {
	demoGridExports.mu.Lock()
	demoGridExports.byID, demoGridExports.order = nil, nil
	demoGridExports.mu.Unlock()
}

func demoExportFor(t *testing.T, content string) string {
	t.Helper()
	url, err := demoGridExport(context.Background(), datagrid.ExportRequest{Format: "csv", CSV: strings.NewReader(content)})
	if err != nil {
		t.Fatalf("demoGridExport: %v", err)
	}
	return url
}

func TestDemoGridExportStoreEvictsOldest(t *testing.T) {
	resetDemoGridExports()
	defer resetDemoGridExports()
	urls := make([]string, 0, demoGridMaxExports+1)
	for i := range demoGridMaxExports + 1 {
		urls = append(urls, demoExportFor(t, fmt.Sprintf("id,amount\n%d,1.0\n", i)))
	}
	demoGridExports.mu.Lock()
	stored := len(demoGridExports.byID)
	_, oldestPresent := demoGridExports.byID[strings.TrimPrefix(urls[0], "/datagrid/exported/")]
	_, newestPresent := demoGridExports.byID[strings.TrimPrefix(urls[len(urls)-1], "/datagrid/exported/")]
	demoGridExports.mu.Unlock()
	if stored != demoGridMaxExports || oldestPresent || !newestPresent {
		t.Fatalf("stored=%d oldestPresent=%v newestPresent=%v", stored, oldestPresent, newestPresent)
	}
}

func TestDemoGridExportStoreDedupesAndCapsSize(t *testing.T) {
	resetDemoGridExports()
	defer resetDemoGridExports()
	if a, b := demoExportFor(t, "id\n1\n"), demoExportFor(t, "id\n1\n"); a != b {
		t.Fatalf("identical content stored twice: %q vs %q", a, b)
	}
	if _, err := demoGridExport(context.Background(), datagrid.ExportRequest{Format: "csv", CSV: strings.NewReader(strings.Repeat("x", demoGridMaxExportBytes+1))}); err == nil {
		t.Fatal("oversized export accepted")
	}
	if _, err := demoGridExport(context.Background(), datagrid.ExportRequest{Format: "csv", CSV: strings.NewReader(strings.Repeat("x", demoGridMaxExportBytes))}); err != nil {
		t.Fatalf("export at cap refused: %v", err)
	}
}

func warningsFor(t *testing.T, policy string) string {
	t.Helper()
	var buf bytes.Buffer
	pluginhost.CheckHostRequirements(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})), policy, hostRequirementModules()...)
	return buf.String()
}

func TestExamplePolicySatisfiesEveryDeclaredHostRequirement(t *testing.T) {
	if got := warningsFor(t, examplePermissionsPolicy); got != "" {
		t.Errorf("policy %q failed host requirement check:\n%s", examplePermissionsPolicy, got)
	}
	for _, want := range []string{"camera=(self)", "microphone=(self)"} {
		if !strings.Contains(examplePermissionsPolicy, want) {
			t.Errorf("PermissionsPolicy %q missing %s", examplePermissionsPolicy, want)
		}
	}
}

func TestHostRequirementCheckFailsOnTheFrameworkDefault(t *testing.T) {
	got := warningsFor(t, "geolocation=(), microphone=(), camera=()")
	if got == "" {
		t.Fatal("check stayed silent on denying policy")
	}
	for _, want := range []string{"scanner", "permissions-policy:camera", "speech", "permissions-policy:microphone"} {
		if !strings.Contains(got, want) {
			t.Errorf("warning missing %q:\n%s", want, got)
		}
	}
}

func TestLocalAIDemoRouteCSPAndSamples(t *testing.T) {
	srv := startServer(t)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/local-ai")
	if err != nil {
		t.Fatalf("GET /local-ai: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /local-ai status=%d", resp.StatusCode)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{"object-src 'none'", "form-action 'self'", "base-uri 'none'", "frame-ancestors 'self'", "img-src 'self' data: blob:", "require-trusted-types-for 'script'", "trusted-types gofastr"} {
		if !strings.Contains(csp, want) {
			t.Errorf("/local-ai CSP missing %q: %s", want, csp)
		}
	}
	for _, name := range []string{"dog.jpg", "street.jpg", "cafe.jpg"} {
		r, err := http.Get(srv.URL + "/local-ai/samples/" + name)
		if err != nil {
			t.Fatalf("GET sample %s: %v", name, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "image/jpeg" {
			t.Errorf("sample %s: %d %q", name, r.StatusCode, r.Header.Get("Content-Type"))
		}
	}
	for _, bad := range []string{"unknown.jpg", "main.go", "..%2Fmain.go"} {
		r, err := http.Get(srv.URL + "/local-ai/samples/" + bad)
		if err != nil {
			t.Fatalf("GET bad sample %s: %v", bad, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("bad sample %s status=%d", bad, r.StatusCode)
		}
	}
}

func TestMintScheduleKeepsNominalRate(t *testing.T) {
	for _, rate := range []int{1, 5, 50, 199, 200, 1000, 6000, 100_000} {
		batch, interval := mintSchedule(rate)
		if (interval < 5*time.Millisecond && batch != 1) || batch < 1 {
			t.Errorf("rate=%d: invalid batch=%d interval=%v", rate, batch, interval)
		}
		achieved := float64(batch) * float64(time.Second) / float64(interval)
		if achieved < float64(rate)*0.9 || achieved > float64(rate)*1.1 {
			t.Errorf("rate=%d: achieved=%.0f (batch=%d interval=%v)", rate, achieved, batch, interval)
		}
	}
}

func TestMintScheduleHandlesNonsenseRates(t *testing.T) {
	for _, rate := range []int{0, -1, -6000} {
		if batch, interval := mintSchedule(rate); batch < 1 || interval <= 0 {
			t.Errorf("rate=%d: batch=%d interval=%v", rate, batch, interval)
		}
	}
}

func startServer(t *testing.T) *httptest.Server {
	t.Helper()
	app, err := newApp()
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	return httptest.NewServer(app.Router())
}
