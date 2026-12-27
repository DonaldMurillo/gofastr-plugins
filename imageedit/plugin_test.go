package imageedit

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "imageedit-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func fullTestServer(t *testing.T) (*httptest.Server, *Plugin) {
	t.Helper()
	return newTestServer(t,
		WithDevGrantAll(),
		WithDemoPage(),
		WithUploadHandler(func(context.Context, UploadRequest) (string, error) { return "up-test", nil }),
		WithExportHandler(func(context.Context, ExportRequest) (string, error) { return "/imageedit/exported/test", nil }),
	)
}

func readResp(t *testing.T, resp *http.Response, err error, label string) (*http.Response, []byte) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, raw
}

func getReq(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	return readResp(t, resp, err, "GET "+url)
}

func postRaw(t *testing.T, url, ct string, body []byte) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, ct, bytes.NewReader(body))
	r, raw := readResp(t, resp, err, "POST "+url)
	return r, string(raw)
}

func postJSON(t *testing.T, url string, body any) (*http.Response, string) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return postRaw(t, url, "application/json", payload)
}

func expectErr(t *testing.T, resp *http.Response, body string, status int, code, label string) {
	t.Helper()
	if resp.StatusCode != status || !strings.Contains(body, code) {
		t.Errorf("%s: status=%d body=%s, want %d %s", label, resp.StatusCode, body, status, code)
	}
}

func mustDecode(t *testing.T, src []byte) *image.NRGBA {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(src))
	if err != nil {
		t.Fatalf("decode image: %v", err)
	}
	return toNRGBA(img)
}

func sampleDoc() Doc {
	return Doc{
		SchemaVersion: SchemaVersion, Src: SrcRef{Kind: "id", Ref: "demo"},
		Annotations: []Annotation{}, Redactions: []Redaction{},
	}
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, c := range []struct{ path, ct string }{
		{EditorHTMLURL, "text/html; charset=utf-8"},
		{EditorJSURL, "text/javascript; charset=utf-8"},
		{EditorCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
		{ConfigScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := getReq(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.ct {
			t.Errorf("%s: status=%d ct=%q want 200 %q body=%s", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), c.ct, body)
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, path := range []string{EditorHTMLURL, EditorJSURL, EditorCSSURL} {
		resp, _ := getReq(t, srv.URL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status=%d", path, resp.StatusCode)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") {
			t.Errorf("%s: framed CSP = %q", path, csp)
		}
		if resp.Header.Get("Cross-Origin-Resource-Policy") == "" {
			t.Errorf("%s: missing CORP relaxation", path)
		}
	}
}

func TestDemoPageContainsMountAndBroker(t *testing.T) {
	srv, _ := fullTestServer(t)
	_, raw := getReq(t, srv.URL+DemoURL)
	page := string(raw)
	for _, want := range []string{`data-fui-plugin="imageedit"`, pluginhost.BrokerScriptURL, AdapterScriptURL, ConfigScriptURL, "connect-src 'none'"} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestMountPublishesFieldName(t *testing.T) {
	custom := string(Mount(MountConfig{DocID: "photos", Field: "photo_ops"}))
	for _, want := range []string{`data-fui-plugin-field="photo_ops"`, `name="photo_ops"`} {
		if !strings.Contains(custom, want) {
			t.Errorf("Mount(custom) missing %q in:\n%s", want, custom)
		}
	}
	if def := string(Mount(MountConfig{DocID: "photos"})); !strings.Contains(def, `data-fui-plugin-field="imageedit_doc"`) {
		t.Errorf("Mount(default) missing default field attr:\n%s", def)
	}
}

func fixtureSource(t *testing.T) []byte {
	t.Helper()
	const w, h = 920, 600
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			i := (y*w + x) * 4
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = uint8(x*255/(w-1)), uint8(y*255/(h-1)), 128, 255
		}
	}
	fillRect(img, 0, 0, 100, 100, rgba{220, 30, 30, 255})
	fillRect(img, 820, 0, 100, 100, rgba{30, 60, 220, 255})
	fillRect(img, 0, 500, 100, 100, rgba{30, 200, 60, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode fixture: %v", err)
	}
	return buf.Bytes()
}

func TestPreviewServerAgreementGolden(t *testing.T) {
	src := fixtureSource(t)
	tok := SampleTokenRect()
	doc := Doc{
		SchemaVersion: SchemaVersion, Src: SrcRef{Kind: "id", Ref: "fixture"},
		Crop: &Rect{20, 40, 900, 560}, Rotate: 90,
		Annotations: []Annotation{
			{ID: "a1", Type: "rect", Color: "#D0342C", Width: 6, X: 120, Y: 160, W: 200, H: 120},
			{ID: "a2", Type: "arrow", Color: "#1C7ED6", Width: 5, X: 700, Y: 500, X2: 820, Y2: 420},
			{ID: "a3", Type: "text", Color: "#2F9E44", Width: 4, Size: 6, X: 200, Y: 560, Text: "APPROVED 042"},
		},
		Redactions: []Redaction{{ID: "r1", Rect: tok, Fill: "#000000"}},
	}
	out, err := renderDoc(src, doc, "", 90)
	if err != nil {
		t.Fatalf("renderDoc: %v", err)
	}
	if out.Width != 560 || out.Height != 900 {
		t.Fatalf("dims = %d×%d, want 560×900", out.Width, out.Height)
	}
	img := mustDecode(t, out.Bytes)
	px := func(x, y int) (uint8, uint8, uint8) {
		i := (y*img.Rect.Dx() + x) * 4
		return img.Pix[i], img.Pix[i+1], img.Pix[i+2]
	}
	if r, g, b := px(510, 50); r < 200 || g > 60 || b > 60 {
		t.Errorf("rotated red block (510,50) = (%d,%d,%d)", r, g, b)
	}
	if r, g, b := px(49, 40); g < 200 || r > 60 || b > 60 {
		t.Errorf("green block (49,40) = (%d,%d,%d)", r, g, b)
	}
	if r, g, b := px(380, 103); r < 180 || g > 90 {
		t.Errorf("rect top border (380,103) = (%d,%d,%d)", r, g, b)
	}
	if r, g, b := px(380, 200); r < 180 && g <= 90 {
		t.Errorf("rect interior (380,200) = (%d,%d,%d), want background", r, g, b)
	}
	if r, g, b := px(42, 200); g < 130 || r > 90 {
		t.Errorf("text 'A' crossbar (42,200) = (%d,%d,%d)", r, g, b)
	}
	rep := out.Report
	if !rep.Pass || rep.RedactionsChecked != 1 || !rep.EXIFStripped || len(rep.Vacuous) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	m := mapRect(tok, effectiveCrop(mustDecode(t, src), doc.Crop), doc.Rotate)
	for _, d := range [][2]int{{m.X + 5, m.Y + 5}, {m.X + m.W/2, m.Y + m.H/2}, {m.X + m.W - 5, m.Y + m.H - 5}} {
		if r, g, b := px(d[0], d[1]); r != 0 || g != 0 || b != 0 {
			t.Errorf("redacted pixel %v = (%d,%d,%d), want black", d, r, g, b)
		}
	}
}

func TestRedactionActuallyRemoves(t *testing.T) {
	tok := SampleTokenRect()
	doc := sampleDoc()
	doc.Redactions = []Redaction{{ID: "r1", Rect: tok, Fill: "#000000"}}
	out, err := renderDoc(SampleImage(), doc, "", 90)
	if err != nil {
		t.Fatalf("renderDoc: %v", err)
	}
	src, img := mustDecode(t, SampleImage()), mustDecode(t, out.Bytes)
	nonBlack := 0
	for y := tok.Y; y < tok.Y+tok.H; y++ {
		for x := tok.X; x < tok.X+tok.W; x++ {
			i := (y*src.Rect.Dx() + x) * 4
			if src.Pix[i] > 40 || src.Pix[i+1] > 40 || src.Pix[i+2] > 40 {
				nonBlack++
			}
		}
	}
	if nonBlack < 100 {
		t.Fatalf("token region has only %d non-black pixels", nonBlack)
	}
	for y := tok.Y; y < tok.Y+tok.H; y += 3 {
		for x := tok.X; x < tok.X+tok.W; x += 3 {
			i := (y*img.Rect.Dx() + x) * 4
			if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
				t.Fatalf("pixel (%d,%d) = (%d,%d,%d), want (0,0,0)", x, y, img.Pix[i], img.Pix[i+1], img.Pix[i+2])
			}
		}
	}
}

func TestRedactionVerifierRejectsLeak(t *testing.T) {
	tok := SampleTokenRect()
	res, err := compose(mustDecode(t, SampleImage()), sampleDoc())
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	rep := verifyRedactions(res.Out, res.Pre, []Rect{tok}, Doc{Redactions: []Redaction{{ID: "r1", Rect: tok, Fill: "#000000"}}})
	if rep.Pass || len(rep.Failed) != 1 || rep.Failed[0] != "r1" {
		t.Fatalf("rep = %+v, want fail [r1]", rep)
	}
}

func exifJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	fillRect(img, 10, 10, 40, 40, rgba{200, 40, 40, 255})
	var clean bytes.Buffer
	if err := jpeg.Encode(&clean, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	seg := append([]byte{0xFF, 0xE1, 0x00, 0x14}, "Exif\x00\x00"...)
	seg = append(seg, 0x4D, 0x4D, 0x00, 0x2A, 0x00, 0x00, 0x00, 0x08, 0x00, 0x00)
	return append(append([]byte{0xFF, 0xD8}, seg...), clean.Bytes()[2:]...)
}

func TestEXIFStrippedFromOutput(t *testing.T) {
	out, err := renderDoc(exifJPEG(t), sampleDoc(), "", 90)
	if err != nil {
		t.Fatalf("renderDoc: %v", err)
	}
	if bytes.Contains(out.Bytes, []byte("Exif\x00\x00")) || !out.Report.EXIFStripped || out.Format != "jpeg" {
		t.Fatalf("EXIF strip failed: format=%q stripped=%v", out.Format, out.Report.EXIFStripped)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(out.Bytes)); err != nil || cfg.Width != 64 || cfg.Height != 64 {
		t.Errorf("decode = %v %dx%d, want 64x64", err, cfg.Width, cfg.Height)
	}
}

func oversizedPNGHeader() []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		panic(err)
	}
	out := buf.Bytes()
	binary.BigEndian.PutUint32(out[16:20], 20000)
	binary.BigEndian.PutUint32(out[20:24], 20000)
	binary.BigEndian.PutUint32(out[29:33], crc32.ChecksumIEEE(out[12:29]))
	return out
}

func TestCapsRejectOversizedBeforeDecode(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithSource(func(context.Context, string) ([]byte, error) {
		return oversizedPNGHeader(), nil
	}))
	resp, body := getReq(t, srv.URL+RoutePrefix+"/img/big")
	expectErr(t, resp, string(body), http.StatusRequestEntityTooLarge, "E_TOO_LARGE", "GET /img/big")

	doc := sampleDoc()
	doc.Src.Ref = "big"
	resp2, body2 := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "doc": doc})
	expectErr(t, resp2, body2, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", "POST /export oversized")
}

func TestImageRouteServesSampleWithDims(t *testing.T) {
	srv, _ := fullTestServer(t)
	resp, body := getReq(t, srv.URL+RoutePrefix+"/img/demo")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" ||
		resp.Header.Get("X-Image-Width") != "960" || resp.Header.Get("X-Image-Height") != "640" {
		t.Fatalf("status=%d ct=%q dims=%sx%s", resp.StatusCode, resp.Header.Get("Content-Type"),
			resp.Header.Get("X-Image-Width"), resp.Header.Get("X-Image-Height"))
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(body)); err != nil || cfg.Width != 960 || cfg.Height != 640 {
		t.Errorf("served decode = %v %dx%d", err, cfg.Width, cfg.Height)
	}
}

func TestImageRouteUnknownIDIs404(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithSource(func(context.Context, string) ([]byte, error) { return nil, nil }))
	resp, body := getReq(t, srv.URL+RoutePrefix+"/img/nope")
	expectErr(t, resp, string(body), http.StatusNotFound, "E_NOT_FOUND", "GET /img/nope")
}

func TestRoutesDenyWithoutGrant(t *testing.T) {
	srv, _ := newTestServer(t)
	deniedCtx := auth.WithTokenScopes(context.Background(), []string{"posts:read"})
	do := func(method, url string, body []byte) (*http.Response, string) {
		req := httptest.NewRequest(method, srv.URL+url, bytes.NewReader(body)).WithContext(deniedCtx)
		rec := httptest.NewRecorder()
		srv.Config.Handler.ServeHTTP(rec, req)
		r, raw := readResp(t, rec.Result(), nil, method+" "+url)
		return r, string(raw)
	}
	resp, body := do(http.MethodGet, RoutePrefix+"/img/demo", nil)
	expectErr(t, resp, body, http.StatusForbidden, "E_CAPABILITY_DENIED", "GET img")
	for _, route := range []string{SaveURL, ExportURL, UploadURL} {
		payload := []byte(`{"docId":"demo","doc":null}`)
		if route == UploadURL {
			payload = SampleImage()
		}
		resp, body := do(http.MethodPost, route, payload)
		expectErr(t, resp, body, http.StatusForbidden, "E_CAPABILITY_DENIED", "POST "+route)
	}
}

func TestUploadFailsClosedWithoutHandler(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	resp, body := postRaw(t, srv.URL+UploadURL, "image/png", SampleImage())
	expectErr(t, resp, body, http.StatusInternalServerError, "E_UPLOAD", "upload without handler")
}

func TestUploadRoundTripStoresAndServes(t *testing.T) {
	uploads := map[string][]byte{}
	srv, _ := newTestServer(t,
		WithDevGrantAll(),
		WithSource(func(_ context.Context, id string) ([]byte, error) { return uploads[id], nil }),
		WithUploadHandler(func(_ context.Context, req UploadRequest) (string, error) {
			id := "up-" + digestHex(req.Bytes)[:8]
			uploads[id] = req.Bytes
			return id, nil
		}),
	)
	resp, body := postRaw(t, srv.URL+UploadURL, "image/png", SampleImage())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("upload status=%d body=%s", resp.StatusCode, body)
	}
	var got struct{ ID string }
	if err := json.Unmarshal([]byte(body), &got); err != nil || got.ID == "" {
		t.Fatalf("upload body = %s (%v)", body, err)
	}
	resp2, b2 := getReq(t, srv.URL+RoutePrefix+"/img/"+got.ID)
	if resp2.StatusCode != http.StatusOK || !bytes.Equal(b2, SampleImage()) {
		t.Errorf("uploaded serve status=%d len=%d", resp2.StatusCode, len(b2))
	}
}

func TestUploadRejectsUndecodableAndCapsDimensions(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(),
		WithUploadHandler(func(context.Context, UploadRequest) (string, error) { return "never", nil }))
	resp, body := postRaw(t, srv.URL+UploadURL, "image/png", []byte("definitely not an image"))
	expectErr(t, resp, body, http.StatusUnsupportedMediaType, "E_BAD_FORMAT", "garbage upload")
	resp, body = postRaw(t, srv.URL+UploadURL, "image/png", oversizedPNGHeader())
	expectErr(t, resp, body, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", "oversized upload")
}

func TestSaveValidatesAndPersistsDoc(t *testing.T) {
	srv, p := fullTestServer(t)
	doc := sampleDoc()
	doc.Rotate = 90
	doc.Annotations = []Annotation{{ID: "a1", Type: "arrow", Color: "#111111", Width: 3, X: 10, Y: 10, X2: 40, Y2: 40}}
	resp, body := postJSON(t, srv.URL+SaveURL, map[string]any{"docId": "p1", "doc": doc, "schemaVersion": SchemaVersion})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d body=%s", resp.StatusCode, body)
	}
	if got, ok := p.LoadDoc(nil, "p1"); !ok || !strings.Contains(got, `"rotate":90`) {
		t.Errorf("LoadDoc = %q ok=%v", got, ok)
	}
	many := make([]Annotation, 100)
	for i := range many {
		many[i] = Annotation{ID: "a", Type: "rect", Color: "#111111", Width: 2, W: 5, H: 5}
	}
	for _, tc := range []struct {
		name string
		edit func(*Doc)
	}{
		{"rotate 45", func(d *Doc) { d.Rotate = 45 }},
		{"bad color", func(d *Doc) {
			d.Annotations = []Annotation{{ID: "a1", Type: "rect", Color: "red", Width: 3, W: 10, H: 10}}
		}},
		{"100 annotations", func(d *Doc) { d.Annotations = many }},
	} {
		bad := sampleDoc()
		tc.edit(&bad)
		resp, body := postJSON(t, srv.URL+SaveURL, map[string]any{"docId": "p1", "doc": bad})
		expectErr(t, resp, body, http.StatusBadRequest, "E_BAD_DOC", tc.name)
	}
}

func TestExportAppliesOpsServerSide(t *testing.T) {
	srv, _ := fullTestServer(t)
	doc := sampleDoc()
	doc.Crop = &Rect{0, 0, 480, 320}
	doc.Rotate = 180
	doc.Redactions = []Redaction{{ID: "r1", Rect: SampleTokenRect(), Fill: "#000000"}}

	resp, body := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "doc": doc})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export status=%d body=%s", resp.StatusCode, body)
	}
	var got struct {
		URL, Format, SHA256  string
		Width, Height, Bytes int
		Verify               bool
		Report               VerifyReport
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("decode: %v\n%s", err, body)
	}
	if got.URL == "" || got.Format != "png" || got.Width != 480 || got.Height != 320 || got.SHA256 == "" || got.Bytes == 0 ||
		!got.Verify || !got.Report.Pass || got.Report.RedactionsChecked != 1 || !got.Report.EXIFStripped || len(got.Report.Failed) != 0 {
		t.Errorf("unexpected export response: %+v", got)
	}
}

func TestExportRefusesDigestMismatch(t *testing.T) {
	srv, _ := fullTestServer(t)
	doc := sampleDoc()
	doc.Src.SHA256 = "deadbeef"
	resp, body := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "doc": doc})
	expectErr(t, resp, body, http.StatusBadRequest, "E_SRC_MISMATCH", "digest mismatch")
}

func TestExportWithCorrectDigestPasses(t *testing.T) {
	srv, _ := fullTestServer(t)
	doc := sampleDoc()
	doc.Src.SHA256 = digestHex(SampleImage())
	if resp, body := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "doc": doc}); resp.StatusCode != http.StatusOK {
		t.Fatalf("matching digest status=%d body=%s", resp.StatusCode, body)
	}
}

func TestExportRejectsCropOutsideImage(t *testing.T) {
	srv, _ := fullTestServer(t)
	doc := sampleDoc()
	doc.Crop = &Rect{5000, 5000, 100, 100}
	resp, body := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "doc": doc})
	expectErr(t, resp, body, http.StatusBadRequest, "E_BAD_DOC", "crop outside")
}

func mustPanic(t *testing.T, fn func(), msg string) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal(msg)
		}
	}()
	fn()
}

func TestWildcardGrantWithoutHandlerPanics(t *testing.T) {
	mustPanic(t, func() { _ = New(WithCapabilities("*:*")) }, "wildcard without handler must panic")
}

func TestWildcardGrantWithHandlerConstructs(t *testing.T) {
	p := New(WithCapabilities("*:*"), WithUploadHandler(func(context.Context, UploadRequest) (string, error) { return "ok", nil }))
	if !slices.Contains(p.Capabilities(), CapUploadImages) {
		t.Errorf("capabilities = %v, want %s", p.Capabilities(), CapUploadImages)
	}
}

func TestBadJPEGQualityPanics(t *testing.T) {
	mustPanic(t, func() { _ = New(WithJPEGQuality(0)) }, "WithJPEGQuality(0) must panic")
}

func TestSampleImageDeterministic(t *testing.T) {
	a, b := SampleImage(), SampleImage()
	if !bytes.Equal(a, b) {
		t.Fatal("SampleImage() not deterministic")
	}
	img := mustDecode(t, a)
	if img.Rect.Dx() != 960 || img.Rect.Dy() != 640 {
		t.Fatalf("sample dims = %dx%d, want 960x640", img.Rect.Dx(), img.Rect.Dy())
	}
	tok, ink := SampleTokenRect(), 0
	for y := tok.Y; y < tok.Y+tok.H; y++ {
		for x := tok.X; x < tok.X+tok.W; x++ {
			i := (y*img.Rect.Dx() + x) * 4
			if img.Pix[i] > 150 && img.Pix[i+1] < 90 {
				ink++
			}
		}
	}
	if ink < 200 {
		t.Fatalf("token region has only %d red-ink pixels", ink)
	}
}

func TestFontTableWellFormed(t *testing.T) {
	if len(bitmapFont) < 40 {
		t.Fatalf("font table has %d glyphs", len(bitmapFont))
	}
	for ch, rows := range bitmapFont {
		for row, bits := range rows {
			if bits > 0x1F {
				t.Errorf("glyph %q row %d = %#x exceeds 5 bits", ch, row, bits)
			}
		}
	}
	for _, ch := range tokenText {
		if _, ok := bitmapFont[ch]; !ok {
			t.Errorf("token char %q missing from font", ch)
		}
	}
	if want := len(tokenText) * 6 * tokenScale; TextWidth(tokenText, tokenScale) != want {
		t.Errorf("TextWidth = %d, want %d", TextWidth(tokenText, tokenScale), want)
	}
}

func TestMapPointRotateInverse(t *testing.T) {
	crop := Rect{10, 20, 300, 200}
	for _, rot := range []int{0, 90, 180, 270} {
		for _, p := range [][2]int{{10, 20}, {15, 25}, {309, 219}, {150, 120}} {
			ox, oy := mapPoint(p[0], p[1], crop, rot)
			var lx, ly int
			switch rot {
			case 90:
				lx, ly = oy, crop.H-1-ox
			case 180:
				lx, ly = crop.W-1-ox, crop.H-1-oy
			case 270:
				lx, ly = crop.W-1-oy, ox
			default:
				lx, ly = ox, oy
			}
			if lx+crop.X != p[0] || ly+crop.Y != p[1] {
				t.Errorf("rot %d: forward(%v)=%v inverse=(%d,%d)", rot, p, [2]int{ox, oy}, lx, ly)
			}
		}
	}
}

func TestRenderDocReportFieldsDerived(t *testing.T) {
	out, err := renderDoc(SampleImage(), sampleDoc(), "", 90)
	if err != nil {
		t.Fatalf("renderDoc: %v", err)
	}
	if !out.Report.DimensionsMatch || scanEXIF("jpeg", exifJPEG(t)) || !scanEXIF("png", out.Bytes) {
		t.Error("derived report or EXIF check failed")
	}
}

func TestRenderDocRejectsUnknownFormat(t *testing.T) {
	if _, err := renderDoc([]byte("not an image at all"), sampleDoc(), "", 90); err != ErrUnsupportedFormat {
		t.Errorf("err = %v, want ErrUnsupportedFormat", err)
	}
}
