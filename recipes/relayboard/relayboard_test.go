package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/DonaldMurillo/gofastr/sqlite/stdlib"
)

const testPostHogKey = "phc_0000000000000000000000000000000000000000"

func serve(t *testing.T, cfg config) (*httptest.Server, *relayboard) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "relayboard.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	fw, rb, err := newApp(db, cfg)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	srv := httptest.NewServer(fw.Router())
	t.Cleanup(srv.Close)
	return srv, rb
}

func fakePostHog(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/flags/" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"flags":{"beta-access":{"enabled":true}}}`)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func client(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func get(t *testing.T, c *http.Client, target string) (int, string) {
	t.Helper()
	resp, err := c.Get(target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func post(t *testing.T, c *http.Client, target string, form url.Values) (int, string) {
	t.Helper()
	resp, err := c.PostForm(target, form)
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get("Location")
}

func whoamiID(t *testing.T, c *http.Client, url string) *string {
	t.Helper()
	status, body := get(t, c, url)
	if status != http.StatusOK {
		t.Fatalf("whoami status = %d, want 200", status)
	}
	var out struct {
		ID *string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("whoami body %q: %v", body, err)
	}
	return out.ID
}

func TestPagesServeWithoutPostHogKey(t *testing.T) {
	srv, rb := serve(t, config{})
	if rb.phMount != "" {
		t.Fatal("phMount set although no POSTHOG_KEY was wired")
	}
	c := client(t)
	for _, path := range []string{"/", "/pricing", "/account", "/beta", "/__site/ab.js"} {
		t.Run(path, func(t *testing.T) {
			status, body := get(t, c, srv.URL+path)
			if status != http.StatusOK || strings.TrimSpace(body) == "" {
				t.Fatalf("GET %s = %d (empty=%v)", path, status, strings.TrimSpace(body) == "")
			}
		})
	}
	if _, body := get(t, c, srv.URL+"/beta"); !strings.Contains(body, `data-beta="no"`) {
		t.Fatal("degraded /beta did not render the invite-only branch")
	}
}

func TestGateAndBootstrapWithFakePostHog(t *testing.T) {
	ph := fakePostHog(t)
	srv, rb := serve(t, config{postHogKey: testPostHogKey, postHogHost: ph.URL})
	if rb.phMount == "" {
		t.Fatal("phMount empty although a key was wired")
	}
	c := client(t)
	if id := whoamiID(t, c, srv.URL+rb.phMount+"/whoami"); id != nil {
		t.Fatalf("anonymous whoami id = %v, want null", *id)
	}
	if status, body := get(t, c, srv.URL+rb.phMount+"/boot.js"); status != http.StatusOK || !strings.Contains(body, testPostHogKey) {
		t.Fatalf("boot.js status=%d, missing key=%v", status, !strings.Contains(body, testPostHogKey))
	}
	if status, body := get(t, c, srv.URL+"/beta"); status != http.StatusOK || !strings.Contains(body, `data-beta="yes"`) {
		t.Fatalf("/beta status=%d, missing data-beta=yes", status)
	}
}

func TestRegisterPinsWhoamiIdentity(t *testing.T) {
	ph := fakePostHog(t)
	srv, rb := serve(t, config{postHogKey: testPostHogKey, postHogHost: ph.URL})
	c := client(t)
	creds := url.Values{"email": {"demo@relayboard.test"}, "password": {"demo-password-1"}}

	if status, _ := post(t, c, srv.URL+"/auth/register", creds); status != http.StatusSeeOther {
		t.Fatalf("register status = %d, want 303", status)
	}
	if id := whoamiID(t, c, srv.URL+rb.phMount+"/whoami"); id != nil {
		t.Fatalf("whoami id = %v after register, want null", *id)
	}
	if status, _ := post(t, c, srv.URL+"/auth/login", creds); status != http.StatusSeeOther {
		t.Fatalf("login status = %d, want 303", status)
	}
	if id := whoamiID(t, c, srv.URL+rb.phMount+"/whoami"); id == nil || *id == "" {
		t.Fatalf("whoami id = %v after login, want user id", id)
	}
}

func TestRegisterReturnsToSignIn(t *testing.T) {
	srv, _ := serve(t, config{})
	c := client(t)
	if _, page := get(t, c, srv.URL+"/account"); !strings.Contains(page, `name="next" type="hidden" value="/account?registered=1"`) {
		t.Fatal("register form carries no next field back to /account")
	}
	form := url.Values{"email": {"again@relayboard.test"}, "password": {"demo-password-1"}, "next": {"/account?registered=1"}}
	var notices [2]string
	for i := range notices {
		if status, loc := post(t, c, srv.URL+"/auth/register", form); status != http.StatusSeeOther || loc != "/account?registered=1" {
			t.Fatalf("register = %d to %q, want 303 to /account?registered=1", status, loc)
		}
		_, body := get(t, c, srv.URL+"/account?registered=1")
		idx := strings.Index(body, "Now log in")
		if idx < 0 {
			t.Fatal("account page shows no log-in notice after register")
		}
		notices[i] = body[idx:][:200]
	}
	if notices[0] != notices[1] {
		t.Fatalf("notice differs for new vs taken address:\n%q\n%q", notices[0], notices[1])
	}
}
