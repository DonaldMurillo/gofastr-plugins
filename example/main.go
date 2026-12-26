// Command example mounts every plugin in this repository as a gallery and integration host.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing/fstest"

	"github.com/DonaldMurillo/gofastr-plugins/calendar"
	"github.com/DonaldMurillo/gofastr-plugins/chart"
	"github.com/DonaldMurillo/gofastr-plugins/datagrid"
	"github.com/DonaldMurillo/gofastr-plugins/formbuilder"
	"github.com/DonaldMurillo/gofastr-plugins/genui"
	"github.com/DonaldMurillo/gofastr-plugins/geomap"
	"github.com/DonaldMurillo/gofastr-plugins/imageedit"
	"github.com/DonaldMurillo/gofastr-plugins/logstream"
	"github.com/DonaldMurillo/gofastr-plugins/mermaid"
	"github.com/DonaldMurillo/gofastr-plugins/monaco"
	"github.com/DonaldMurillo/gofastr-plugins/pdf"
	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr-plugins/richtext"
	"github.com/DonaldMurillo/gofastr-plugins/scanner"
	"github.com/DonaldMurillo/gofastr-plugins/speech"
	"github.com/DonaldMurillo/gofastr-plugins/sqlnotebook"
	"github.com/DonaldMurillo/gofastr-plugins/tour"
	"github.com/DonaldMurillo/gofastr-plugins/whiteboard"
	coreapp "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core/middleware"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const examplePermissionsPolicy = "geolocation=(), microphone=(self), camera=(self)"

func newApp() (*framework.App, error) {
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{
		Name:            "gofastr-plugins-example",
		SecurityHeaders: middleware.SecurityHeadersConfig{PermissionsPolicy: examplePermissionsPolicy},
	}))

	app.RegisterPlugin(richtext.New(richtext.WithDevGrantAll(), richtext.WithDemoPage(), richtext.WithDemoRoute("/richtext"), richtext.WithTrustedMount()))
	app.RegisterPlugin(mermaid.New(mermaid.WithDevGrantAll(), mermaid.WithDemoPage()))
	app.RegisterPlugin(monaco.New(monaco.WithDevGrantAll(), monaco.WithDemoPage()))
	app.RegisterPlugin(tour.New(tour.WithDevGrantAll(), tour.WithDemoPage()))
	app.RegisterPlugin(geomap.New(geomap.WithDevGrantAll(), geomap.WithDemoPage(), geomap.WithGeocoder(demoGeocoder)))
	app.RegisterPlugin(pdf.New(pdf.WithDevGrantAll(), pdf.WithDemoPage(), pdf.WithMode(pdf.ModeRedact), pdf.WithExportHandler(demoExport)))
	app.RegisterPlugin(datagrid.New(
		datagrid.WithDevGrantAll(), datagrid.WithDemoPage(), datagrid.WithRowsSource(demoGridDataset.rows),
		datagrid.WithCellWriteHandler(demoGridDataset.writeCell), datagrid.WithExportHandler(demoGridExport), datagrid.WithDemoDoc(demoGridDoc()),
	))
	app.RegisterPlugin(chart.New(chart.WithDevGrantAll(), chart.WithDemoPage()))
	app.RegisterPlugin(logstream.New(logstream.WithDevGrantAll(), logstream.WithDemoPage(), logstream.WithSource(demoLogs.source), logstream.WithDemoControlURL(demoLogControlPath)))
	app.RegisterPlugin(genui.New(genui.WithDevGrantAll(), genui.WithDemoPage()))
	app.RegisterPlugin(scanner.New(scanner.WithDevGrantAll(), scanner.WithDemoPage()))
	app.RegisterPlugin(sqlnotebook.New(sqlnotebook.WithDevGrantAll(), sqlnotebook.WithDemoPage()))
	app.RegisterPlugin(imageedit.New(
		imageedit.WithDevGrantAll(), imageedit.WithDemoPage(), imageedit.WithSource(demoImageeditSource),
		imageedit.WithUploadHandler(demoImageeditUpload), imageedit.WithExportHandler(demoImageeditExport),
	))
	app.RegisterPlugin(formbuilder.New(formbuilder.WithDevGrantAll(), formbuilder.WithDemoPage()))
	app.RegisterPlugin(calendar.New(calendar.WithDevGrantAll(), calendar.WithDemoPage(), calendar.WithEventsSource(demoCalendarEvents), calendar.WithDemoDoc(demoCalendarDoc())))

	wbHub := newWhiteboardHub()
	app.RegisterPlugin(whiteboard.New(whiteboard.WithDevGrantAll(), whiteboard.WithDemoPage(), whiteboard.WithRoomHub(wbHub.Subscribe, wbHub.Publish)))

	speechRuntime, speechModels := demoSpeechAssets()
	app.RegisterPlugin(speech.New(speech.WithRuntime(speechRuntime), speech.WithModels(speechModels), speech.WithDemoPage()))

	if err := app.InitPlugins(); err != nil {
		return nil, err
	}
	rt := app.Router()
	registerDemoGridExportRoute(rt)
	registerDemoImageeditExportRoute(rt)
	registerShell(rt)
	registerRecipePages(rt)
	registerDemoExportRoute(rt)
	registerDemoLogControlRoute(rt)
	registerLocalAIDemo(rt, speechRuntime, speechModels)

	uihost.New(coreapp.NewApp("gofastr-plugins-example").WithTheme(theme.Default(theme.Overrides{}))).Mount(rt)
	pluginhost.CheckHostRequirements(slog.Default(), examplePermissionsPolicy, hostRequirementModules()...)
	return app, nil
}

func hostRequirementModules() []pluginhost.ClientModule {
	sm := speech.New().Manifest()
	return []pluginhost.ClientModule{
		{Name: scanner.Name, Manifest: scanner.New().Manifest()},
		{Name: speech.Name, Manifest: pluginhost.Manifest{
			Entry: sm.Entry, Title: sm.Title, Schema: sm.Schema,
			CSP: sm.CSP, Capabilities: sm.Capabilities, HostRequirements: sm.HostRequirements,
		}},
	}
}

func envOrFS(env string, fallback fs.FS) fs.FS {
	if d := os.Getenv(env); d != "" {
		return os.DirFS(d)
	}
	return fallback
}

func demoSpeechAssets() (rtFS, mdFS fs.FS) {
	return envOrFS("GOFASTR_SPEECH_RUNTIME_DIR", demoSpeechRuntimeFS), envOrFS("GOFASTR_SPEECH_MODEL_DIR", demoSpeechModelsFS)
}

var (
	demoSpeechRuntimeFS = fstest.MapFS{}
	demoSpeechModelsFS  = fstest.MapFS{}
)

var demoPlaces = []geomap.GeocodeResult{
	{Label: "New York, United States", Lat: 40.7128, Lng: -74.0060},
	{Label: "Newark, New Jersey, United States", Lat: 40.7357, Lng: -74.1724},
	{Label: "London, United Kingdom", Lat: 51.5074, Lng: -0.1278},
	{Label: "Tokyo, Japan", Lat: 35.6762, Lng: 139.6503},
	{Label: "Sydney, Australia", Lat: -33.8688, Lng: 151.2093},
	{Label: "São Paulo, Brazil", Lat: -23.5505, Lng: -46.6333},
	{Label: "Reykjavík, Iceland", Lat: 64.1466, Lng: -21.9426},
	{Label: "Nairobi, Kenya", Lat: -1.2921, Lng: 36.8219},
}

func demoGeocoder(_ context.Context, query string) ([]geomap.GeocodeResult, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil
	}
	var out []geomap.GeocodeResult
	for _, pl := range demoPlaces {
		if strings.Contains(strings.ToLower(pl.Label), q) {
			out = append(out, pl)
		}
	}
	return out, nil
}

func main() {
	app, err := newApp()
	if err != nil {
		log.Fatalf("newApp: %v", err)
	}
	log.Printf("plugins available: %s@%s", richtext.Name, richtext.Version)
	addr := ":0"
	if p := os.Getenv("PORT"); p != "" {
		addr = ":" + p
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	fmt.Printf("gofastr-plugins example listening on http://localhost:%d/\n", ln.Addr().(*net.TCPAddr).Port)
	log.Fatal(http.Serve(ln, app.Router()))
}

func shortHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func demoExport(_ context.Context, req pdf.ExportRequest) (string, error) {
	id := shortHash(req.Bytes)
	demoExports.mu.Lock()
	if demoExports.byID == nil {
		demoExports.byID = map[string][]byte{}
	}
	demoExports.byID[id] = req.Bytes
	demoExports.mu.Unlock()
	return "/pdf/exported/" + id, nil
}

var demoExports struct {
	mu   sync.Mutex
	byID map[string][]byte
}

func registerDemoExportRoute(rt interface{ Get(string, http.Handler) }) {
	rt.Get("/pdf/exported/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		demoExports.mu.Lock()
		b, ok := demoExports.byID[r.PathValue("id")]
		demoExports.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `inline; filename="export.pdf"`)
		_, _ = w.Write(b)
	}))
}
