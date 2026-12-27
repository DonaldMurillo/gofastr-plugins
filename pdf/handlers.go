package pdf

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const maxEnvelopeBytes int64 = 1 << 20

func (p *Plugin) handleSave(w http.ResponseWriter, r *http.Request) {
	if !p.mode.allowsAnnotate() {
		writeJSONError(w, http.StatusForbidden, "E_MODE_DENIED", "save requires annotate or redact mode")
		return
	}
	if !p.allow(r, "document:write") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxEnvelopeBytes)
	var body struct {
		DocID         string          `json:"docId"`
		Doc           json.RawMessage `json:"doc"`
		SchemaVersion string          `json:"schemaVersion"`
		Rev           int             `json:"rev"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", err.Error())
		return
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if body.SchemaVersion == "" {
		body.SchemaVersion = SchemaVersion
	}
	overlay, parseErr := decodeOverlay(body.Doc)
	if parseErr != nil {
		overlay = Overlay{SchemaVersion: body.SchemaVersion, Rev: body.Rev}
	}
	req := SaveRequest{
		DocID: body.DocID, Doc: overlay, DocJSON: canonicalDocJSON(body.Doc),
		SchemaVersion: body.SchemaVersion, Rev: body.Rev,
	}
	if err := p.saveHandler(r.Context(), req); err != nil {
		writeHandlerErr(w, "E_SAVE", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "docId": req.DocID})
}

func (p *Plugin) handleExport(w http.ResponseWriter, r *http.Request) {
	if !p.mode.allowsAnnotate() {
		writeJSONError(w, http.StatusForbidden, "E_MODE_DENIED", "export requires annotate or redact mode")
		return
	}
	kind := normalizeExportKind(r.Header.Get("X-Export-Kind"))
	if kind == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "unknown X-Export-Kind "+r.Header.Get("X-Export-Kind"))
		return
	}
	if kind == ExportKindRedact && !p.mode.allowsRedact() {
		writeJSONError(w, http.StatusForbidden, "E_MODE_DENIED", "redact export requires redact mode")
		return
	}
	if !p.allow(r, CapPDFExport) {
		pluginhost.WriteCapabilityDenied(w, CapPDFExport)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", err.Error())
		return
	}
	var report json.RawMessage
	if h := strings.TrimSpace(r.Header.Get("X-Export-Report")); h != "" {
		report = json.RawMessage(h)
	}
	docID := strings.TrimSpace(r.Header.Get("X-Export-DocID"))
	if docID == "" {
		docID = defaultDocID
	}
	if p.exportHandler == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_EXPORT", "no export handler configured (supply WithExportHandler)")
		return
	}
	url, err := p.exportHandler(r.Context(), ExportRequest{
		DocID: docID, Kind: kind, Bytes: data,
		Filename: sanitizeExportFilename(r.Header.Get("X-Export-Filename")), Report: report,
	})
	if err != nil {
		writeHandlerErr(w, "E_EXPORT", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": url})
}

func normalizeExportKind(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", ExportKindExport:
		return ExportKindExport
	case ExportKindDownload, ExportKindPrint, ExportKindRedact:
		return strings.ToLower(strings.TrimSpace(v))
	}
	return ""
}

func (p *Plugin) handleDoc(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:read") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "missing doc id")
		return
	}
	data, err := p.source(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_DOC", err.Error())
		return
	}
	if len(data) == 0 {
		writeJSONError(w, http.StatusNotFound, "E_NOT_FOUND", "unknown doc id")
		return
	}
	if int64(len(data)) > p.maxBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", "document exceeds MaxBytes")
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func writeHandlerErr(w http.ResponseWriter, code string, err error) {
	if errors.Is(err, ErrConflict) {
		writeJSONError(w, http.StatusConflict, "E_CONFLICT", err.Error())
		return
	}
	writeJSONError(w, http.StatusInternalServerError, code, err.Error())
}

func canonicalDocJSON(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return string(raw)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	body := map[string]any{"error": code}
	if message != "" {
		body["message"] = message
	}
	writeJSON(w, status, body)
}

func sanitizeExportFilename(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if i := strings.LastIndexAny(raw, `/\`); i >= 0 {
		raw = raw[i+1:]
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == ' ' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
		if b.Len() >= 128 {
			break
		}
	}
	name := strings.TrimSpace(b.String())
	if strings.Trim(name, ".") == "" {
		return ""
	}
	return name
}
