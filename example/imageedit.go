package main

import (
	"context"
	"net/http"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/imageedit"
)

var demoImageeditStores struct {
	mu      sync.Mutex
	uploads map[string][]byte
	exports map[string]imageeditExport
}

type imageeditExport struct {
	bytes  []byte
	format string
}

func demoImageeditUpload(_ context.Context, req imageedit.UploadRequest) (string, error) {
	id := shortHash(req.Bytes)
	demoImageeditStores.mu.Lock()
	if demoImageeditStores.uploads == nil {
		demoImageeditStores.uploads = map[string][]byte{}
	}
	demoImageeditStores.uploads[id] = req.Bytes
	demoImageeditStores.mu.Unlock()
	return id, nil
}

func demoImageeditSource(_ context.Context, id string) ([]byte, error) {
	demoImageeditStores.mu.Lock()
	b, ok := demoImageeditStores.uploads[id]
	demoImageeditStores.mu.Unlock()
	if ok {
		return b, nil
	}
	return imageedit.SampleImage(), nil
}

func demoImageeditExport(_ context.Context, req imageedit.ExportRequest) (string, error) {
	id := shortHash(req.Bytes)
	demoImageeditStores.mu.Lock()
	if demoImageeditStores.exports == nil {
		demoImageeditStores.exports = map[string]imageeditExport{}
	}
	demoImageeditStores.exports[id] = imageeditExport{bytes: req.Bytes, format: req.Format}
	demoImageeditStores.mu.Unlock()
	return "/imageedit/exported/" + id, nil
}

func registerDemoImageeditExportRoute(rt interface{ Get(string, http.Handler) }) {
	rt.Get("/imageedit/exported/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		demoImageeditStores.mu.Lock()
		e, ok := demoImageeditStores.exports[r.PathValue("id")]
		demoImageeditStores.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		mime := "image/png"
		if e.format == "jpeg" {
			mime = "image/jpeg"
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", `inline; filename="export.`+e.format+`"`)
		_, _ = w.Write(e.bytes)
	}))
}
