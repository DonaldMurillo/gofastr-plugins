// Package demo serves the SPA examples' shared counter API.
package demo

import (
	_ "embed"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"sync/atomic"

	"github.com/DonaldMurillo/gofastr-plugins/spa"
	"github.com/DonaldMurillo/gofastr/core/middleware"
	"github.com/DonaldMurillo/gofastr/framework"
)

//go:embed style.css
var stylesheet string

// TrustedTypes permits a frontend runtime's named policies.
func TrustedTypes(policies ...string) framework.AppOption {
	return framework.WithSecurityHeaders(middleware.SecurityHeadersConfig{TrustedTypesPolicies: policies})
}

// Run mounts the frontend and starts the example server.
func Run(options ...framework.AppOption) {
	app := framework.NewApp(options...)
	app.RegisterPlugin(spa.New("/app", os.DirFS("../frontend/dist")))
	app.Router().GetFunc("/demo.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, stylesheet)
	})

	var count atomic.Int64
	writeCount := func(w http.ResponseWriter, value int64) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]int64{"count": value})
	}
	app.Router().GetFunc("/api/counter", func(w http.ResponseWriter, r *http.Request) {
		writeCount(w, count.Load())
	})
	//gofastr:allow(GOFASTR1902) The public demo updates a disposable in-memory counter.
	app.Router().PostFunc("/api/counter", func(w http.ResponseWriter, r *http.Request) {
		writeCount(w, count.Add(1))
	})

	addr := os.Getenv("PORT")
	if addr == "" {
		addr = "127.0.0.1:8096"
	}
	if err := app.Start(addr); err != nil {
		log.Fatal(err)
	}
}
