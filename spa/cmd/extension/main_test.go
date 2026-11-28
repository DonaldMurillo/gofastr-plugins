package main

import (
	"strings"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	values := map[string]any{"devURL": "http://127.0.0.1:5185/", "devScript": "dev:vite"}
	cfg, err := loadConfig(values)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FrontendDir != "frontend" || cfg.DevURL != "http://127.0.0.1:5185" ||
		cfg.devAddr != "127.0.0.1:5185" || cfg.DevScript != "dev:vite" || cfg.BuildScript != "build" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadConfigRejectsInvalidValues(t *testing.T) {
	for _, tt := range []struct{ key, value, want string }{
		{"frontEnd", "typo", "unknown field"},
		{"frontendDir", "../app", "relative to the settings file"},
		{"devURL", "http://example.org:5173", "loopback HTTP origin"},
		{"devURL", "http://127.0.0.1:5173/app/", "loopback HTTP origin"},
		{"devScript", "--if-present", "must name npm scripts"},
	} {
		t.Run(tt.key+"/"+tt.value, func(t *testing.T) {
			if _, err := loadConfig(map[string]any{tt.key: tt.value}); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("loadConfig returned %v, want error containing %q", err, tt.want)
			}
		})
	}
}
