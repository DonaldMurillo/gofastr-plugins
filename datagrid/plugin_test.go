package datagrid

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func testColumns() []Column {
	return []Column{
		{Field: "id", Header: "ID", Width: 120, Sortable: true},
		{Field: "name", Header: "Name", Sortable: true, Editable: true},
		{Field: "amount", Header: "Amount", Type: "number", Sortable: true},
	}
}

type testDataset struct {
	mu    sync.RWMutex
	edits map[string]map[string]string
}

const testRows = 1000

func (d *testDataset) baseRow(n int) Row {
	amt := (n * 7919) % 9973
	cells := map[string]string{"id": fmt.Sprintf("ROW-%06d", n), "name": fmt.Sprintf("User %d", n), "amount": fmt.Sprintf("%d.%d", amt/10, amt%10)}
	d.mu.RLock()
	for k, v := range d.edits[cells["id"]] {
		cells[k] = v
	}
	d.mu.RUnlock()
	return Row{ID: cells["id"], Cells: cells}
}

func (d *testDataset) rows(_ context.Context, q RowsQuery) (RowsPage, error) {
	idx := make([]int, 0, testRows)
	lf := strings.ToLower(q.Filter)
	for n := range testRows {
		if lf != "" {
			hit := false
			for _, v := range d.baseRow(n).Cells {
				if strings.Contains(strings.ToLower(v), lf) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		idx = append(idx, n)
	}
	num := map[string]bool{}
	for _, c := range q.Columns {
		if c.Type == "number" {
			num[c.Field] = true
		}
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ra, rb := d.baseRow(idx[a]), d.baseRow(idx[b])
		for _, s := range q.Sort {
			va, vb := ra.Cells[s.Field], rb.Cells[s.Field]
			c := strings.Compare(va, vb)
			if num[s.Field] {
				fa, _ := strconv.ParseFloat(va, 64)
				fb, _ := strconv.ParseFloat(vb, 64)
				c = cmp.Compare(fa, fb)
			}
			if s.Dir == "desc" {
				c = -c
			}
			if c != 0 {
				return c < 0
			}
		}
		return false
	})
	lastRow := len(idx)
	if q.StartRow >= len(idx) {
		return RowsPage{Rows: []Row{}, LastRow: lastRow}, nil
	}
	end := min(q.EndRow, len(idx))
	page := make([]Row, 0, end-q.StartRow)
	for _, n := range idx[q.StartRow:end] {
		page = append(page, d.baseRow(n))
	}
	return RowsPage{Rows: page, LastRow: lastRow}, nil
}

func (d *testDataset) writeCell(_ context.Context, req CellWriteRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.edits == nil {
		d.edits = map[string]map[string]string{}
	}
	if d.edits[req.RowID] == nil {
		d.edits[req.RowID] = map[string]string{}
	}
	d.edits[req.RowID][req.Field] = req.Value
	return nil
}

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "datagrid-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func fullTestServer(t *testing.T) (*httptest.Server, *Plugin, *testDataset) {
	t.Helper()
	ds := &testDataset{}
	srv, p := newTestServer(t, WithDevGrantAll(), WithDemoPage(), WithRowsSource(ds.rows), WithCellWriteHandler(ds.writeCell),
		WithExportHandler(func(context.Context, ExportRequest) (string, error) { return "/datagrid/exported/test", nil }),
		WithDemoDoc(Doc{SchemaVersion: SchemaVersion, Columns: testColumns(), PageSize: 100}))
	return srv, p, ds
}

func doReq(t *testing.T, resp *http.Response, err error, label string) (*http.Response, string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

func getURL(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	return doReq(t, resp, err, "GET "+url)
}

func postRaw(t *testing.T, url, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	return doReq(t, resp, err, "POST "+url)
}

func postJSON(t *testing.T, url string, body any) (*http.Response, string) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return postRaw(t, url, string(payload))
}

func postCtx(h http.Handler, url, body string, ctx context.Context) (*http.Response, string) {
	req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := rec.Result()
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

func mustRowsPage(t *testing.T, srv *httptest.Server, body map[string]any) RowsPage {
	t.Helper()
	resp, raw := postJSON(t, srv.URL+RowsURL, body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rows status=%d body=%s", resp.StatusCode, raw)
	}
	var page RowsPage
	if err := json.Unmarshal([]byte(raw), &page); err != nil {
		t.Fatalf("decode rows: %v", err)
	}
	return page
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	for _, c := range []struct{ path, wantCT string }{
		{GridHTMLURL, "text/html; charset=utf-8"},
		{GridJSURL, "text/javascript; charset=utf-8"},
		{GridCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
		{ConfigScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := getURL(t, srv.URL+c.path)
		if resp.Header.Get("Content-Type") != c.wantCT || resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status=%d ct=%q body=%s", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	for _, path := range []string{GridHTMLURL, GridJSURL, GridCSSURL} {
		resp, _ := getURL(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if resp.StatusCode != http.StatusOK || !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") ||
			!strings.Contains(csp, "form-action 'none'") || resp.Header.Get("Cross-Origin-Resource-Policy") == "" {
			t.Errorf("%s: bad headers status=%d csp=%q corp=%q", path, resp.StatusCode, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
}

func TestDemoPageContainsMountAndBroker(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	_, page := getURL(t, srv.URL+DemoURL)
	for _, want := range []string{`data-fui-plugin="datagrid"`, pluginhost.BrokerScriptURL, AdapterScriptURL, ConfigScriptURL} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestMountPublishesFieldName(t *testing.T) {
	html := string(Mount(MountConfig{DocID: "orders", Field: "orders_view", Doc: `{"pageSize":50}`}))
	for _, want := range []string{`data-fui-plugin-field="orders_view"`, `name="orders_view"`} {
		if !strings.Contains(html, want) {
			t.Errorf("Mount(custom) missing %q", want)
		}
	}
	if def := string(Mount(MountConfig{DocID: "orders"})); !strings.Contains(def, `data-fui-plugin-field="datagrid_doc"`) {
		t.Errorf("Mount(default) missing default field")
	}
}

func TestRowsRoundTripSortsAndFiltersServerSide(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	page := mustRowsPage(t, srv, map[string]any{"docId": "demo", "startRow": 0, "endRow": 3, "sort": []map[string]any{{"field": "amount", "dir": "asc"}}, "columns": testColumns()})
	if len(page.Rows) != 3 || page.LastRow != testRows || page.Rows[0].ID != "ROW-000000" || page.Rows[0].Cells["amount"] != "0.0" {
		t.Fatalf("asc page = %+v", page)
	}
	maxT, maxN := -1, -1
	for n := range testRows {
		if v := (n * 7919) % 9973; v > maxT {
			maxT, maxN = v, n
		}
	}
	page = mustRowsPage(t, srv, map[string]any{"docId": "demo", "startRow": 0, "endRow": 1, "sort": []map[string]any{{"field": "amount", "dir": "desc"}}, "columns": testColumns()})
	if wantID, wantAmt := fmt.Sprintf("ROW-%06d", maxN), fmt.Sprintf("%d.%d", maxT/10, maxT%10); page.Rows[0].ID != wantID || page.Rows[0].Cells["amount"] != wantAmt {
		t.Fatalf("numeric desc = %v want %s/%s", page.Rows[0], wantID, wantAmt)
	}
	page = mustRowsPage(t, srv, map[string]any{"docId": "demo", "startRow": 0, "endRow": 100, "filter": "USER 42", "columns": testColumns()})
	if page.LastRow < 1 || page.Rows[0].ID != "ROW-000042" {
		t.Fatalf("filter page = %+v", page)
	}
}

func TestRowsProjectedToRequestedColumns(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	page := mustRowsPage(t, srv, map[string]any{"docId": "demo", "startRow": 0, "endRow": 5, "columns": []map[string]any{{"field": "name", "header": "Name"}}})
	if len(page.Rows) != 5 {
		t.Fatalf("page len=%d", len(page.Rows))
	}
	for _, row := range page.Rows {
		if len(row.Cells) != 1 || row.Cells["name"] == "" {
			t.Fatalf("row %s cells=%v", row.ID, row.Cells)
		}
	}
}

func TestTwoKeySortAppliesSecondaryKeyOnTies(t *testing.T) {
	ds := &testDataset{}
	for _, n := range []int{1, 2, 3} {
		if err := ds.writeCell(context.Background(), CellWriteRequest{RowID: fmt.Sprintf("ROW-%06d", n), Field: "amount", Value: "42.0"}); err != nil {
			t.Fatalf("writeCell: %v", err)
		}
	}
	page, err := ds.rows(context.Background(), RowsQuery{StartRow: 0, EndRow: testRows, Sort: []SortModel{{Field: "amount", Dir: "asc"}, {Field: "name", Dir: "asc"}}, Columns: testColumns()})
	if err != nil {
		t.Fatalf("rows: %v", err)
	}
	pos := map[string]int{}
	for i, row := range page.Rows {
		pos[row.ID] = i
	}
	for _, id := range []string{"ROW-000001", "ROW-000002", "ROW-000003"} {
		if _, ok := pos[id]; !ok {
			t.Fatalf("row %s missing", id)
		}
	}
	if !(pos["ROW-000001"] < pos["ROW-000002"] && pos["ROW-000002"] < pos["ROW-000003"]) {
		t.Fatalf("secondary sort failed: %d %d %d", pos["ROW-000001"], pos["ROW-000002"], pos["ROW-000003"])
	}
}

func TestRowsPageTooLarge(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	resp, raw := postJSON(t, srv.URL+RowsURL, map[string]any{"docId": "demo", "startRow": 0, "endRow": 100000, "columns": testColumns()})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "E_PAGE_TOO_LARGE") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestRowsValidation(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	for _, c := range []struct {
		name string
		body map[string]any
	}{
		{"inverted range", map[string]any{"startRow": 10, "endRow": 10, "columns": testColumns()}},
		{"negative start", map[string]any{"startRow": -1, "endRow": 10, "columns": testColumns()}},
		{"bad sort dir", map[string]any{"startRow": 0, "endRow": 10, "sort": []map[string]any{{"field": "amount", "dir": "up"}}, "columns": testColumns()}},
		{"empty sort field", map[string]any{"startRow": 0, "endRow": 10, "sort": []map[string]any{{"field": "", "dir": "asc"}}, "columns": testColumns()}},
	} {
		c.body["docId"] = "demo"
		if resp, raw := postJSON(t, srv.URL+RowsURL, c.body); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status=%d body=%s", c.name, resp.StatusCode, raw)
		}
	}
}

func TestEnvelopeRejectsTrailingData(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	valid := map[string]struct {
		url  string
		body any
	}{
		"rows":   {RowsURL, map[string]any{"docId": "demo", "startRow": 0, "endRow": 5, "columns": testColumns()}},
		"cell":   {CellWriteURL, map[string]any{"docId": "demo", "rowId": "ROW-000001", "field": "name", "value": "x"}},
		"export": {ExportURL, map[string]any{"docId": "demo", "format": "csv", "columns": testColumns()}},
		"save":   {SaveURL, map[string]any{"docId": "demo", "doc": map[string]any{"schemaVersion": SchemaVersion, "columns": testColumns()}}},
	}
	for key, v := range valid {
		base, _ := json.Marshal(v.body)
		for _, trailer := range []string{`{"second":"object"}`, "garbage"} {
			if resp, raw := postRaw(t, srv.URL+v.url, string(base)+trailer); resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "E_BAD_JSON") {
				t.Errorf("%s+%q: status=%d body=%s", key, trailer, resp.StatusCode, raw)
			}
		}
		for _, trailer := range []string{"", "\n", "   \n\t "} {
			if resp, raw := postRaw(t, srv.URL+v.url, string(base)+trailer); resp.StatusCode == http.StatusBadRequest && strings.Contains(raw, "E_BAD_JSON") {
				t.Errorf("%s+%q: rejected clean body: %s", key, trailer, raw)
			}
		}
	}
}

func TestCellWriteRoundTripAndOverlay(t *testing.T) {
	srv, _, ds := fullTestServer(t)
	if resp, raw := postJSON(t, srv.URL+CellWriteURL, map[string]any{"docId": "demo", "rowId": "ROW-000007", "field": "name", "value": "Edited Name"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("cell write status=%d body=%s", resp.StatusCode, raw)
	}
	if page, err := ds.rows(context.Background(), RowsQuery{StartRow: 7, EndRow: 8, Columns: testColumns()}); err != nil || len(page.Rows) != 1 || page.Rows[0].Cells["name"] != "Edited Name" {
		t.Fatalf("overlay missing: %+v err=%v", page.Rows, err)
	}
}

func TestCellWriteValidation(t *testing.T) {
	srv, _, _ := fullTestServer(t)
	for _, body := range []map[string]any{{"rowId": "", "field": "name", "value": "x"}, {"rowId": "ROW-000001", "field": "", "value": "x"}} {
		if resp, raw := postJSON(t, srv.URL+CellWriteURL, body); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("cell write %v: status=%d body=%s", body, resp.StatusCode, raw)
		}
	}
}

func TestExportRunsHostSideWithSortedCSV(t *testing.T) {
	var gotBytes []byte
	var gotCount int
	ds := &testDataset{}
	srv, _ := newTestServer(t, WithDevGrantAll(), WithRowsSource(ds.rows),
		WithExportHandler(func(_ context.Context, req ExportRequest) (string, error) {
			b, err := io.ReadAll(req.CSV)
			if err != nil {
				return "", err
			}
			gotBytes, gotCount = b, req.RowCount
			return "/datagrid/exported/x", nil
		}))
	resp, raw := postJSON(t, srv.URL+ExportURL, map[string]any{
		"docId": "demo", "format": "csv", "sort": []map[string]any{{"field": "amount", "dir": "asc"}}, "filter": "User 7", "columns": testColumns(),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export status=%d body=%s", resp.StatusCode, raw)
	}
	var out struct {
		URL      string `json:"url"`
		RowCount int    `json:"rowCount"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out.URL != "/datagrid/exported/x" {
		t.Fatalf("decode export = %+v err=%v", out, err)
	}
	wantAmt := map[string]string{}
	for n := range testRows {
		if strings.Contains(fmt.Sprintf("User %d", n), "User 7") {
			t2 := (n * 7919) % 9973
			wantAmt[fmt.Sprintf("ROW-%06d", n)] = fmt.Sprintf("%d.%d", t2/10, t2%10)
		}
	}
	lines := strings.Split(strings.TrimSpace(string(gotBytes)), "\n")
	if out.RowCount != len(wantAmt) || gotCount != len(wantAmt) || len(lines) != len(wantAmt)+1 || lines[0] != "ID,Name,Amount" {
		t.Fatalf("export mismatch count=%d/%d lines=%d want=%d", out.RowCount, gotCount, len(lines), len(wantAmt))
	}
	prev := -1.0
	for _, line := range lines[1:] {
		parts := strings.Split(line, ",")
		amt, ok := wantAmt[parts[0]]
		if !ok || parts[2] != amt {
			t.Fatalf("unexpected csv row %q", line)
		}
		v, _ := strconv.ParseFloat(amt, 64)
		if prev != -1.0 && v < prev {
			t.Fatalf("csv not sorted: %f after %f", v, prev)
		}
		prev = v
	}
	if resp, raw = postJSON(t, srv.URL+ExportURL, map[string]any{"format": "xlsx", "columns": testColumns()}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown format status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestExportSanitizesFormulaCells(t *testing.T) {
	var gotBytes []byte
	ds := &testDataset{}
	edits := map[string]string{
		"=1+1": "'=1+1", "+SUM(A1:A9)": "'+SUM(A1:A9)", "-2+3": "'-2+3", "@cmd|' /C calc'": "'@cmd|' /C calc'",
		"\ttab-leading": "'\ttab-leading", "\rCR-leading": "'\rCR-leading", "plain value": "plain value", "mid=equals": "mid=equals",
	}
	srv, _ := newTestServer(t, WithDevGrantAll(), WithRowsSource(ds.rows),
		WithExportHandler(func(_ context.Context, req ExportRequest) (string, error) {
			var err error
			gotBytes, err = io.ReadAll(req.CSV)
			return "/x", err
		}))
	wantVal, i := map[string]string{}, 0
	for payload := range edits {
		id := fmt.Sprintf("ROW-%06d", i)
		_ = ds.writeCell(context.Background(), CellWriteRequest{RowID: id, Field: "name", Value: payload})
		wantVal[id] = payload
		i++
	}
	if resp, raw := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "format": "csv", "columns": []map[string]any{{"field": "id"}, {"field": "name", "header": "=HEADER"}}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("export status=%d body=%s", resp.StatusCode, raw)
	}
	recs, err := csv.NewReader(bytes.NewReader(gotBytes)).ReadAll()
	if err != nil || len(recs) != 1+testRows || recs[0][1] != "'=HEADER" {
		t.Fatalf("recs len=%d header=%v err=%v", len(recs), recs[0], err)
	}
	checked := 0
	for _, rec := range recs[1:] {
		if wantPayload, ok := wantVal[rec[0]]; ok {
			checked++
			if rec[1] != edits[wantPayload] {
				t.Errorf("cell %q exported as %q, want %q", wantPayload, rec[1], edits[wantPayload])
			}
		}
	}
	if checked != len(edits) {
		t.Fatalf("checked %d, want %d", checked, len(edits))
	}
}

func TestExportSourceErrorFailsRequest(t *testing.T) {
	handlerCalled := false
	srv, _ := newTestServer(t, WithDevGrantAll(),
		WithRowsSource(func(_ context.Context, q RowsQuery) (RowsPage, error) {
			if q.StartRow > 0 {
				return RowsPage{}, fmt.Errorf("disk on fire at row %d", q.StartRow)
			}
			return RowsPage{Rows: []Row{{ID: "ROW-000000", Cells: map[string]string{"id": "ROW-000000"}}}, LastRow: -1}, nil
		}),
		WithExportHandler(func(context.Context, ExportRequest) (string, error) { handlerCalled = true; return "/x", nil }))
	resp, raw := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "format": "csv", "columns": testColumns()})
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(raw, "E_EXPORT") || !strings.Contains(raw, "disk on fire") || handlerCalled {
		t.Fatalf("status=%d called=%v body=%s", resp.StatusCode, handlerCalled, raw)
	}
}

func TestSaveRoundTripRestoresViewState(t *testing.T) {
	srv, p, _ := fullTestServer(t)
	doc := map[string]any{"schemaVersion": SchemaVersion, "columns": testColumns(), "sort": []map[string]any{{"field": "amount", "dir": "desc"}}, "filter": "User 1", "pageSize": 50}
	if resp, raw := postJSON(t, srv.URL+SaveURL, map[string]any{"docId": "demo", "doc": doc, "schemaVersion": SchemaVersion}); resp.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d body=%s", resp.StatusCode, raw)
	}
	if got, ok := p.LoadDoc(context.Background(), "demo"); !ok || !strings.Contains(got, `"filter":"User 1"`) || !strings.Contains(got, `"pageSize":50`) {
		t.Fatalf("LoadDoc=%q", got)
	}
	if _, body := getURL(t, srv.URL+DemoURL); !strings.Contains(body, "User 1") {
		t.Fatal("demo page missing saved view state")
	}
}

func TestSaveNormalizesDocBeforePersist(t *testing.T) {
	srv, p, _ := fullTestServer(t)
	if resp, raw := postJSON(t, srv.URL+SaveURL, map[string]any{
		"docId": "demo", "doc": map[string]any{"schemaVersion": SchemaVersion, "columns": testColumns(), "pageSize": 100000}, "schemaVersion": SchemaVersion,
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d body=%s", resp.StatusCode, raw)
	}
	if got, ok := p.LoadDoc(context.Background(), "demo"); !ok || !strings.Contains(got, `"pageSize":100`) || strings.Contains(got, "100000") {
		t.Fatalf("LoadDoc not normalized: %q", got)
	}
	tooManySorts := make([]map[string]any, maxSortKeys+1)
	for i := range tooManySorts {
		tooManySorts[i] = map[string]any{"field": "amount", "dir": "asc"}
	}
	for name, doc := range map[string]map[string]any{
		"too many sort keys": {"schemaVersion": SchemaVersion, "columns": testColumns(), "sort": tooManySorts},
		"filter too long":    {"schemaVersion": SchemaVersion, "columns": testColumns(), "filter": strings.Repeat("x", maxFilterLen+1)},
		"bad sort dir":       {"schemaVersion": SchemaVersion, "columns": testColumns(), "sort": []map[string]any{{"field": "amount", "dir": "up"}}},
	} {
		if resp, raw := postJSON(t, srv.URL+SaveURL, map[string]any{"docId": "demo", "doc": doc, "schemaVersion": SchemaVersion}); resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "E_BAD_DOC") {
			t.Errorf("%s: status=%d body=%s", name, resp.StatusCode, raw)
		}
	}
}

func TestCapabilityGate(t *testing.T) {
	enforcing, granted := New(WithRowsSource((&testDataset{}).rows)), New(WithDevGrantAll(), WithRowsSource((&testDataset{}).rows))
	deniedCtx := auth.WithTokenScopes(context.Background(), []string{"posts:read"})
	for _, cap := range []string{"data:read", CapDataWrite, CapDataExport} {
		req := httptest.NewRequest(http.MethodPost, RowsURL, nil).WithContext(deniedCtx)
		if enforcing.allow(req, cap) || !granted.allow(req, cap) {
			t.Errorf("gate mismatch for %s", cap)
		}
	}
}

func TestRoutesDeniedWithoutCapability(t *testing.T) {
	ds := &testDataset{}
	srv, _ := newTestServer(t, WithRowsSource(ds.rows), WithCellWriteHandler(ds.writeCell),
		WithExportHandler(func(context.Context, ExportRequest) (string, error) { return "/x", nil }))
	deniedCtx := auth.WithTokenScopes(context.Background(), []string{"posts:read"})
	for _, url := range []string{RowsURL, CellWriteURL, ExportURL, SaveURL} {
		resp, raw := postCtx(srv.Config.Handler, url, `{"startRow":0,"endRow":10}`, deniedCtx)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(raw, "E_CAPABILITY_DENIED") {
			t.Errorf("%s: status=%d body=%s", url, resp.StatusCode, raw)
		}
	}
}

func TestCapabilityGateRealRequests(t *testing.T) {
	ds := &testDataset{}
	var cellCalls, saveCalls, exportCalls int
	srv, _ := newTestServer(t, WithRowsSource(ds.rows),
		WithCellWriteHandler(func(context.Context, CellWriteRequest) error { cellCalls++; return nil }),
		WithSaveHandler(func(context.Context, SaveRequest) error { saveCalls++; return nil }),
		WithExportHandler(func(context.Context, ExportRequest) (string, error) { exportCalls++; return "/x", nil }))
	bodies := map[string]string{
		RowsURL:      `{"docId":"demo","startRow":0,"endRow":5,"columns":[]}`,
		CellWriteURL: `{"docId":"demo","rowId":"ROW-000001","field":"name","value":"x"}`,
		ExportURL:    `{"docId":"demo","format":"csv","columns":[]}`,
		SaveURL:      `{"docId":"demo","doc":{"schemaVersion":"` + SchemaVersion + `"},"schemaVersion":"` + SchemaVersion + `"}`,
	}
	deniedCtx := auth.WithTokenScopes(context.Background(), []string{"posts:read"})
	for url, body := range bodies {
		if resp, raw := postCtx(srv.Config.Handler, url, body, deniedCtx); resp.StatusCode != http.StatusForbidden || !strings.Contains(raw, "E_CAPABILITY_DENIED") {
			t.Errorf("denied %s: status=%d body=%s", url, resp.StatusCode, raw)
		}
	}
	if cellCalls+saveCalls+exportCalls != 0 {
		t.Fatalf("denied token reached handler: %d/%d/%d", cellCalls, saveCalls, exportCalls)
	}
	for url, body := range bodies {
		if resp, raw := postCtx(srv.Config.Handler, url, body, context.Background()); resp.StatusCode != http.StatusOK {
			t.Errorf("anon %s: status=%d body=%s", url, resp.StatusCode, raw)
		}
	}
	if cellCalls != 1 || saveCalls != 1 || exportCalls != 1 {
		t.Fatalf("anon calls = %d/%d/%d", cellCalls, saveCalls, exportCalls)
	}
}

func TestWildcardGrantsReachWiredHandlers(t *testing.T) {
	ds := &testDataset{}
	for _, caps := range [][]string{{"data:*", "theme:read"}, {"*:*"}, {"*:write"}} {
		var cellCalls, exportCalls int
		srv, _ := newTestServer(t, WithCapabilities(caps...), WithRowsSource(ds.rows),
			WithCellWriteHandler(func(context.Context, CellWriteRequest) error { cellCalls++; return nil }),
			WithExportHandler(func(context.Context, ExportRequest) (string, error) { exportCalls++; return "/x", nil }))
		if resp, raw := postJSON(t, srv.URL+CellWriteURL, map[string]any{"docId": "demo", "rowId": "ROW-000001", "field": "name", "value": "x"}); resp.StatusCode != http.StatusOK {
			t.Errorf("caps=%v /cell: status=%d body=%s", caps, resp.StatusCode, raw)
		}
		if resp, raw := postJSON(t, srv.URL+ExportURL, map[string]any{"docId": "demo", "format": "csv", "columns": []map[string]any{{"field": "name"}}}); resp.StatusCode != http.StatusOK {
			t.Errorf("caps=%v /export: status=%d body=%s", caps, resp.StatusCode, raw)
		}
		if cellCalls != 1 || exportCalls != 1 {
			t.Errorf("caps=%v: cell=%d export=%d", caps, cellCalls, exportCalls)
		}
	}
}

func TestRoutesFailClosedWithoutHandlers(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithRowsSource((&testDataset{}).rows))
	for url, body := range map[string]string{
		CellWriteURL: `{"docId":"demo","rowId":"ROW-000001","field":"name","value":"x"}`,
		ExportURL:    `{"docId":"demo","format":"csv","columns":[]}`,
		SaveURL:      `{"docId":"demo","doc":{"schemaVersion":"` + SchemaVersion + `"},"schemaVersion":"` + SchemaVersion + `"}`,
	} {
		if resp, raw := postJSON(t, srv.URL+url, json.RawMessage(body)); resp.StatusCode != http.StatusInternalServerError || !strings.Contains(raw, "E_") {
			t.Errorf("POST %s without handler: status=%d body=%s", url, resp.StatusCode, raw)
		}
	}
	if resp, raw := postJSON(t, srv.URL+RowsURL, map[string]any{"docId": "demo", "startRow": 0, "endRow": 5, "columns": testColumns()}); resp.StatusCode != http.StatusOK {
		t.Errorf("POST /rows: status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestOptionalCapabilitiesGrantedByHandlers(t *testing.T) {
	ds := &testDataset{}
	plain := New(WithRowsSource(ds.rows))
	full := New(WithRowsSource(ds.rows), WithCellWriteHandler(ds.writeCell), WithExportHandler(func(context.Context, ExportRequest) (string, error) { return "/x", nil }))
	if len(plain.Capabilities()) != 2 {
		t.Fatalf("plain caps = %v", plain.Capabilities())
	}
	for _, want := range []string{"data:read", "theme:read", CapDataWrite, CapDataExport} {
		if !slices.Contains(full.Capabilities(), want) {
			t.Errorf("full caps missing %s", want)
		}
	}
	if !slices.Contains(full.Manifest().Capabilities, CapDataExport) {
		t.Errorf("manifest missing data:export")
	}
}

func TestNewPanicsOnMissingSourceOrHandlerlessCapability(t *testing.T) {
	rs := WithRowsSource((&testDataset{}).rows)
	for _, c := range []struct {
		name string
		opts []Option
		want string
	}{
		{"no rows source", nil, "no rows source"},
		{"write without handler", []Option{rs, WithCapabilities("data:read", "theme:read", CapDataWrite)}, "data:write granted but no cell write handler"},
		{"export without handler", []Option{rs, WithCapabilities("data:read", "theme:read", CapDataExport)}, "data:export granted but no export handler"},
		{"resource wildcard write without handler", []Option{rs, WithCapabilities("data:*")}, "data:write granted but no cell write handler"},
		{"grant-all without handlers", []Option{rs, WithCapabilities("*:*")}, "data:write granted but no cell write handler"},
		{"verb wildcard write without handler", []Option{rs, WithCapabilities("*:write")}, "data:write granted but no cell write handler"},
		{"verb wildcard export without handler", []Option{rs, WithCapabilities("*:export")}, "data:export granted but no export handler"},
	} {
		func() {
			defer func() {
				if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), c.want) {
					t.Errorf("%s: panic=%v want %q", c.name, r, c.want)
				}
			}()
			_ = New(c.opts...)
		}()
	}
}

func TestConfigScriptPublishesOptionalCaps(t *testing.T) {
	ds := &testDataset{}
	exp := WithExportHandler(func(context.Context, ExportRequest) (string, error) { return "/x", nil })
	if s := string(New(WithRowsSource(ds.rows)).configScriptBytes()); !strings.Contains(s, `"writeEnabled":false`) {
		t.Errorf("plain config = %s", s)
	}
	for _, opts := range [][]Option{
		{WithRowsSource(ds.rows), WithCellWriteHandler(ds.writeCell), exp},
		{WithRowsSource(ds.rows), WithCapabilities("data:*"), WithCellWriteHandler(ds.writeCell), exp},
	} {
		if s := string(New(opts...).configScriptBytes()); !strings.Contains(s, `"writeEnabled":true`) || !strings.Contains(s, `"exportEnabled":true`) {
			t.Errorf("config = %s", s)
		}
	}
}

func TestManifestInvariants(t *testing.T) {
	_, p, _ := fullTestServer(t)
	m := p.Manifest()
	if m.Isolation != pluginhost.IsolationSandboxOpaque || m.SandboxString() != "allow-scripts" || m.Schema != SchemaVersion || m.Entry != GridHTMLURL || m.Validate() != nil {
		t.Fatalf("manifest = %+v err=%v", m, m.Validate())
	}
}
