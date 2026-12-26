package datagrid

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const (
	maxEnvelopeBytes int64 = 64 << 10
	maxPageSize            = 500
	maxSortKeys            = 4
	maxFilterLen           = 256
	maxColumns             = 64
	exportPageSize         = 5000
)

func (p *Plugin) handleRows(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "data:read") {
		pluginhost.WriteCapabilityDenied(w, "data:read")
		return
	}
	if p.rowsSource == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_ROWS", "no rows source configured (supply WithRowsSource)")
		return
	}
	var body struct {
		DocID    string      `json:"docId"`
		StartRow int         `json:"startRow"`
		EndRow   int         `json:"endRow"`
		Sort     []SortModel `json:"sort"`
		Filter   string      `json:"filter"`
		Columns  []Column    `json:"columns"`
	}
	if !decodeEnvelope(w, r, &body) {
		return
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if body.StartRow < 0 || body.EndRow <= body.StartRow {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "need 0 <= startRow < endRow")
		return
	}
	if body.EndRow-body.StartRow > maxPageSize {
		writeJSONError(w, http.StatusBadRequest, "E_PAGE_TOO_LARGE", "page size exceeds the bridge limit")
		return
	}
	cols, ok := validateQueryView(w, "E_BAD_REQUEST", body.Sort, body.Filter, body.Columns)
	if !ok {
		return
	}
	page, err := p.rowsSource(r.Context(), RowsQuery{
		DocID: body.DocID, StartRow: body.StartRow, EndRow: body.EndRow,
		Sort: body.Sort, Filter: body.Filter, Columns: cols,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_ROWS", err.Error())
		return
	}
	if want := body.EndRow - body.StartRow; want > 0 && len(page.Rows) > want {
		page.Rows = page.Rows[:want]
	}
	page = projectRows(page, cols)
	if page.Rows == nil {
		page.Rows = []Row{}
	}
	writeJSON(w, http.StatusOK, page)
}

func projectRows(page RowsPage, cols []Column) RowsPage {
	if len(cols) == 0 || len(page.Rows) == 0 {
		return page
	}
	for i := range page.Rows {
		cells := make(map[string]string, len(cols))
		for _, c := range cols {
			if v, ok := page.Rows[i].Cells[c.Field]; ok {
				cells[c.Field] = v
			}
		}
		page.Rows[i].Cells = cells
	}
	return page
}

func validateQueryView(w http.ResponseWriter, errCode string, sort []SortModel, filter string, cols []Column) ([]Column, bool) {
	if err := validateSortModel(sort); err != nil {
		writeJSONError(w, http.StatusBadRequest, errCode, err.Error())
		return nil, false
	}
	if len(filter) > maxFilterLen {
		writeJSONError(w, http.StatusBadRequest, errCode, "filter too long")
		return nil, false
	}
	norm, err := normalizeColumns(cols)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, errCode, err.Error())
		return nil, false
	}
	return norm, true
}

func validateSortModel(sort []SortModel) error {
	if len(sort) > maxSortKeys {
		return errors.New("too many sort keys")
	}
	for _, s := range sort {
		if strings.TrimSpace(s.Field) == "" {
			return errors.New("empty sort field")
		}
		if s.Dir != "asc" && s.Dir != "desc" {
			return errors.New("sort dir must be asc or desc")
		}
	}
	return nil
}

func normalizeColumns(cols []Column) ([]Column, error) {
	if len(cols) > maxColumns {
		return nil, errors.New("too many columns")
	}
	out := make([]Column, 0, len(cols))
	for _, c := range cols {
		field := strings.TrimSpace(c.Field)
		if field == "" {
			return nil, errors.New("empty column field")
		}
		if len(field) > 64 {
			return nil, errors.New("column field too long")
		}
		header := strings.TrimSpace(c.Header)
		if header == "" {
			header = field
		}
		if c.Type != "" && c.Type != "text" && c.Type != "number" {
			return nil, errors.New("column type must be text or number")
		}
		if c.Width < 0 || c.Width > 4096 {
			c.Width = 0
		}
		c.Field, c.Header = field, header
		out = append(out, c)
	}
	return out, nil
}

func (p *Plugin) handleCellWrite(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapDataWrite) {
		pluginhost.WriteCapabilityDenied(w, CapDataWrite)
		return
	}
	if p.cellWriteHandl == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_WRITE", "no cell write handler configured (supply WithCellWriteHandler)")
		return
	}
	var body struct {
		DocID string `json:"docId"`
		RowID string `json:"rowId"`
		Field string `json:"field"`
		Value string `json:"value"`
	}
	if !decodeEnvelope(w, r, &body) {
		return
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if strings.TrimSpace(body.RowID) == "" || strings.TrimSpace(body.Field) == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "rowId and field are required")
		return
	}
	if len(body.Value) > maxFilterLen {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "value too long")
		return
	}
	if err := p.cellWriteHandl(r.Context(), CellWriteRequest{DocID: body.DocID, RowID: body.RowID, Field: body.Field, Value: body.Value}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_WRITE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (p *Plugin) handleExport(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapDataExport) {
		pluginhost.WriteCapabilityDenied(w, CapDataExport)
		return
	}
	if p.exportHandler == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_EXPORT", "no export handler configured (supply WithExportHandler)")
		return
	}
	var body struct {
		DocID   string      `json:"docId"`
		Format  string      `json:"format"`
		Columns []Column    `json:"columns"`
		Sort    []SortModel `json:"sort"`
		Filter  string      `json:"filter"`
	}
	if !decodeEnvelope(w, r, &body) {
		return
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if strings.ToLower(strings.TrimSpace(body.Format)) != "csv" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "unknown export format (only \"csv\")")
		return
	}
	cols, ok := validateQueryView(w, "E_BAD_REQUEST", body.Sort, body.Filter, body.Columns)
	if !ok {
		return
	}
	tmp, rowCount, err := p.streamCSV(r.Context(), body.DocID, cols, body.Sort, body.Filter)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_EXPORT", "rows source failed during the export scan: "+err.Error())
		return
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	url, err := p.exportHandler(r.Context(), ExportRequest{
		DocID: body.DocID, Format: "csv", Columns: cols, Sort: body.Sort, Filter: body.Filter, CSV: tmp, RowCount: rowCount,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_EXPORT", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": url, "rowCount": rowCount})
}

func (p *Plugin) streamCSV(ctx context.Context, docID string, cols []Column, sort []SortModel, filter string) (*os.File, int, error) {
	f, err := os.CreateTemp("", "datagrid-export-*.csv")
	if err != nil {
		return nil, 0, fmt.Errorf("create export spill file: %w", err)
	}
	discard := func() { _ = f.Close(); _ = os.Remove(f.Name()) }
	w := csv.NewWriter(f)
	if len(cols) > 0 {
		header := make([]string, len(cols))
		for i, c := range cols {
			header[i] = sanitizeCSVCell(c.Header)
		}
		_ = w.Write(header)
	}
	total := 0
	for start := 0; ; start += exportPageSize {
		page, err := p.rowsSource(ctx, RowsQuery{DocID: docID, StartRow: start, EndRow: start + exportPageSize, Sort: sort, Filter: filter, Columns: cols})
		if err != nil {
			discard()
			return nil, 0, err
		}
		for _, row := range page.Rows {
			rec := make([]string, len(cols))
			for i, c := range cols {
				rec[i] = sanitizeCSVCell(row.Cells[c.Field])
			}
			_ = w.Write(rec)
			total++
		}
		if len(page.Rows) == 0 || (page.LastRow >= 0 && start+len(page.Rows) >= page.LastRow) {
			break
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		discard()
		return nil, 0, fmt.Errorf("write export spill file: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		discard()
		return nil, 0, fmt.Errorf("rewind export spill file: %w", err)
	}
	return f, total, nil
}

func sanitizeCSVCell(s string) string {
	if len(s) > 0 {
		switch s[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + s
		}
	}
	return s
}

func (p *Plugin) handleSave(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapDataWrite) {
		pluginhost.WriteCapabilityDenied(w, CapDataWrite)
		return
	}
	if p.cellWriteHandl == nil || p.saveHandler == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", "view-state persistence is not wired (supply WithCellWriteHandler)")
		return
	}
	var body struct {
		DocID         string          `json:"docId"`
		Doc           json.RawMessage `json:"doc"`
		SchemaVersion string          `json:"schemaVersion"`
	}
	if !decodeEnvelope(w, r, &body) {
		return
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if body.SchemaVersion == "" {
		body.SchemaVersion = SchemaVersion
	}
	var doc Doc
	if len(body.Doc) > 0 && string(body.Doc) != "null" {
		if err := json.Unmarshal(body.Doc, &doc); err != nil {
			writeJSONError(w, http.StatusBadRequest, "E_BAD_DOC", err.Error())
			return
		}
	}
	cols, ok := validateQueryView(w, "E_BAD_DOC", doc.Sort, doc.Filter, doc.Columns)
	if !ok {
		return
	}
	doc.Columns = cols
	if doc.PageSize < 1 || doc.PageSize > maxPageSize {
		doc.PageSize = defaultPageSize
	}
	if doc.SchemaVersion == "" {
		doc.SchemaVersion = body.SchemaVersion
	}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", err.Error())
		return
	}
	if err := p.saveHandler(r.Context(), SaveRequest{DocID: body.DocID, Doc: doc, DocJSON: string(docJSON), SchemaVersion: body.SchemaVersion}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "docId": body.DocID})
}

func decodeEnvelope(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxEnvelopeBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", err.Error())
		return false
	}
	rest, err := io.ReadAll(io.MultiReader(dec.Buffered(), r.Body))
	if err != nil || len(bytes.TrimSpace(rest)) > 0 {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", "trailing data after the JSON value")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	body := map[string]string{"error": code}
	if message != "" {
		body["message"] = message
	}
	writeJSON(w, status, body)
}
