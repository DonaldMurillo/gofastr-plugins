package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalAIDemoRouteCSPAndSamples(t *testing.T) {
	app, err := newApp()
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/local-ai")
	if err != nil {
		t.Fatalf("GET /local-ai: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /local-ai status=%d want 200", resp.StatusCode)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, want := range []string{
		"object-src 'none'",
		"form-action 'self'",
		"base-uri 'none'",
		"frame-ancestors 'self'",
		"img-src 'self' data: blob:",
		"require-trusted-types-for 'script'",
		"trusted-types gofastr",
	} {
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
		if r.StatusCode != http.StatusOK {
			t.Errorf("sample %s status=%d want 200", name, r.StatusCode)
		}
		if ct := r.Header.Get("Content-Type"); ct != "image/jpeg" {
			t.Errorf("sample %s Content-Type=%q want image/jpeg", name, ct)
		}
	}

	for _, bad := range []string{"unknown.jpg", "main.go", "..%2Fmain.go"} {
		r, err := http.Get(srv.URL + "/local-ai/samples/" + bad)
		if err != nil {
			t.Fatalf("GET bad sample %s: %v", bad, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Errorf("bad sample %s status=%d want 404", bad, r.StatusCode)
		}
	}
}
