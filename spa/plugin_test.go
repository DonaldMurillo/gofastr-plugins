package spa_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/spa"
	"github.com/DonaldMurillo/gofastr/framework"
)

func TestStaticMount(t *testing.T) {
	app := framework.NewApp()
	app.Router().GetFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ok":true}`)
	})
	app.RegisterPlugin(spa.Static("/app/", fstest.MapFS{
		"index.html":    {Data: []byte("<html>SPA</html>")},
		"assets/app.js": {Data: []byte("export {}")},
		".env":          {Data: []byte("private")},
	}))
	if err := app.InitPlugins(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{http.MethodGet, "/app/", 200, "<html>SPA</html>"},
		{http.MethodGet, "/app/projects/jane.doe", 200, "<html>SPA</html>"},
		{http.MethodHead, "/app/projects/42", 200, ""},
		{http.MethodGet, "/app/assets/app.js", 200, "export {}"},
		{http.MethodGet, "/app/assets/missing.JS", 404, "404 page not found\n"},
		{http.MethodGet, "/app/.env", 404, "404 page not found\n"},
		{http.MethodGet, "/api/status", 200, `{"ok":true}`},
		{http.MethodGet, "/other", 404, "404 page not found\n"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			response := httptest.NewRecorder()
			app.Router().ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
			if response.Code != tc.status || response.Body.String() != tc.body {
				t.Fatalf("got %d %q, want %d %q", response.Code, response.Body.String(), tc.status, tc.body)
			}
		})
	}
}

func TestProxyMount(t *testing.T) {
	type forwardedRequest struct {
		method, path, body, host string
	}
	forwarded := make(chan forwardedRequest, 1)
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		forwarded <- forwardedRequest{r.Method, r.URL.RequestURI(), string(body), r.Header.Get("X-Forwarded-Host")}
		w.WriteHeader(http.StatusCreated)
	}))
	defer node.Close()

	app := framework.NewApp()
	app.Router().GetFunc("/app/api/status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	app.RegisterPlugin(spa.Proxy("/app", node.URL))
	if err := app.InitPlugins(); err != nil {
		t.Fatal(err)
	}

	response := httptest.NewRecorder()
	app.Router().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/app/api/status", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("Go API returned %d", response.Code)
	}

	response = httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "http://public.example/app/path%20name?q=a%2Bb", strings.NewReader("payload"))
	request.Header.Set("X-Forwarded-Host", "spoof.example")
	app.Router().ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("proxy returned %d, want 201", response.Code)
	}
	want := forwardedRequest{http.MethodPost, "/app/path%20name?q=a%2Bb", "payload", "public.example"}
	select {
	case got := <-forwarded:
		if got != want {
			t.Fatalf("forwarded %+v, want %+v", got, want)
		}
	default:
		t.Fatal("request did not reach the upstream")
	}
}

func TestNewUsesManagedNodeOnlyInDev(t *testing.T) {
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "node dev server")
	}))
	defer node.Close()
	t.Setenv("GOFASTR_NODE_DEV_URL", node.URL)
	t.Setenv("GOFASTR_DEV", "1")
	for _, tc := range []struct{ env, want string }{{"development", "node dev server"}, {"production", "built SPA"}} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv("GOFASTR_ENV", tc.env)
			app := framework.NewApp().RegisterPlugin(spa.New("/app", fstest.MapFS{
				"index.html": {Data: []byte("built SPA")},
			}))
			if err := app.InitPlugins(); err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			app.Router().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/app/", nil))
			if response.Code != http.StatusOK || response.Body.String() != tc.want {
				t.Fatalf("got %d %q, want 200 %q", response.Code, response.Body.String(), tc.want)
			}
		})
	}
}

func TestRootAndDefaultMounts(t *testing.T) {
	for _, order := range [][]string{{"/", ""}, {"", "/"}} {
		app := framework.NewApp()
		for _, prefix := range order {
			body := "default"
			if prefix == "/" {
				body = "root"
			}
			app.RegisterPlugin(spa.Static(prefix, fstest.MapFS{"index.html": {Data: []byte(body)}}))
		}
		if err := app.InitPlugins(); err != nil {
			t.Fatal(err)
		}
		for url, body := range map[string]string{"/": "root", spa.RoutePrefix + "/": "default"} {
			response := httptest.NewRecorder()
			app.Router().ServeHTTP(response, httptest.NewRequest(http.MethodGet, url, nil))
			if response.Code != http.StatusOK || response.Body.String() != body {
				t.Errorf("mount order %q: GET %s returned %d %q, want 200 %q", order, url, response.Code, response.Body.String(), body)
			}
		}
	}
}

func TestRootMountPreservesAPIResponses(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "frontend")
	}))
	defer upstream.Close()
	for _, plugin := range []*spa.Plugin{
		spa.Static("/", fstest.MapFS{"index.html": {Data: []byte("frontend")}}),
		spa.Proxy("/", upstream.URL),
	} {
		app := framework.NewApp(framework.WithAPIPrefix("/v1")).RegisterPlugin(plugin)
		app.Router().PostFunc("/v1/counter", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
		ready, stopped := make(chan string, 1), make(chan error, 1)
		app.OnReady(func(addr string) { ready <- addr })
		go func() { stopped <- app.Start("127.0.0.1:0") }()
		var addr string
		select {
		case addr = <-ready:
		case err := <-stopped:
			t.Fatalf("GoFastr exited before listening: %v", err)
		case <-time.After(5 * time.Second):
			t.Fatal("GoFastr did not listen")
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := app.Shutdown(ctx); err != nil {
				t.Error(err)
			}
			select {
			case err := <-stopped:
				if err != nil {
					t.Error(err)
				}
			case <-ctx.Done():
				t.Error(ctx.Err())
			}
		})
		client := &http.Client{Timeout: 5 * time.Second}
		for _, tc := range []struct {
			method, path, wantType, wantAllow string
			status                            int
		}{
			{http.MethodGet, "/v1/missing", "application/problem+json", "", http.StatusNotFound},
			{http.MethodGet, "/v1/counter", "application/problem+json", "POST", http.StatusMethodNotAllowed},
			{http.MethodPost, "/v1/counter", "", "", http.StatusNoContent},
			{http.MethodGet, "/v1-guide", "text/html", "", http.StatusOK},
		} {
			req, err := http.NewRequest(tc.method, "http://"+addr+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept", "text/html")
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != tc.status || !strings.HasPrefix(res.Header.Get("Content-Type"), tc.wantType) || res.Header.Get("Allow") != tc.wantAllow {
				t.Errorf("%s %s returned %d, Content-Type %q, Allow %q", tc.method, tc.path, res.StatusCode, res.Header.Get("Content-Type"), res.Header.Get("Allow"))
			}
		}
	}
}

func TestStaticFallbackRequiresNavigation(t *testing.T) {
	app := framework.NewApp().RegisterPlugin(spa.Static("/app", fstest.MapFS{"index.html": {Data: []byte("shell")}}))
	if err := app.InitPlugins(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, accept, fetchMode string
		status                  int
	}{
		{"/app/about", "text/html,application/xhtml+xml;q=0.9", "navigate", http.StatusOK},
		{"/app/about", "text/html;q=0,*/*", "", http.StatusNotFound},
		{"/app/about", "text/html", "cors", http.StatusNotFound},
		{"/app/about", "*/*", "", http.StatusNotFound},
		{"/app/about", "application/json", "", http.StatusNotFound},
		{"/app/site.webmanifest", "text/html", "navigate", http.StatusNotFound},
		{"/app/assets/font.otf", "text/html", "navigate", http.StatusNotFound},
	} {
		t.Run(tc.path+" "+tc.accept+" "+tc.fetchMode, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Accept", tc.accept)
			req.Header.Set("Sec-Fetch-Mode", tc.fetchMode)
			res := httptest.NewRecorder()
			app.Router().ServeHTTP(res, req)
			if res.Code != tc.status || !strings.Contains(res.Header().Get("Vary"), "Accept") {
				t.Fatalf("got %d, Vary %q, want %d with negotiation", res.Code, res.Header().Get("Vary"), tc.status)
			}
		})
	}
}

func TestProxyKeepsUpstreamRedirectsOnPublicOrigin(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		location := "https://accounts.example/signin"
		switch r.URL.Path {
		case "/app/internal":
			location = "http://" + r.Host + "/app/about%20us?q=1#details"
		case "/app/network-path":
			location = "//" + r.Host + "/app/about"
		case "/app/double-slash":
			location = "http://" + r.Host + "//about"
		}
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	}))
	defer upstream.Close()
	app := framework.NewApp().RegisterPlugin(spa.Proxy("/app", upstream.URL))
	if err := app.InitPlugins(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/app/internal":     "/app/about%20us?q=1#details",
		"/app/network-path": "/app/about",
		"/app/double-slash": "/.//about",
		"/app/external":     "https://accounts.example/signin",
	} {
		res := httptest.NewRecorder()
		app.Router().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "https://public.example"+path, nil))
		if res.Code != http.StatusFound || res.Header().Get("Location") != want {
			t.Errorf("%s got %d, Location %q, want 302 %q", path, res.Code, res.Header().Get("Location"), want)
		}
	}
}

func TestInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		plugin *spa.Plugin
		want   string
	}{
		{"invalid prefix", spa.Static("/app/../other", nil), "invalid mount path"},
		{"nil build", spa.Static("/app", nil), "filesystem is required"},
		{"missing index", spa.Static("/app", fstest.MapFS{}), "index.html"},
		{"invalid upstream", spa.Proxy("/app", "http://localhost:5173/subpath"), "HTTP(S) origin"},
		{"empty upstream", spa.Proxy("/app", ""), "HTTP(S) origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := framework.NewApp().RegisterPlugin(tc.plugin)
			if err := app.InitPlugins(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("InitPlugins() = %v, want error containing %q", err, tc.want)
			}
		})
	}
}
