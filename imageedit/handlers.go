package imageedit

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strings"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const maxEnvelopeBytes int64 = 64 << 10 // 64 KiB

type docEnvelope struct {
	DocID         string          `json:"docId"`
	Doc           json.RawMessage `json:"doc"`
	SchemaVersion string          `json:"schemaVersion"`
	Rev           int             `json:"rev"`
}

func (p *Plugin) handleImage(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:read") {
		pluginhost.WriteCapabilityDenied(w, "document:read")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "missing image id")
		return
	}
	src, ok := p.resolveSource(w, r, id, "unknown image id", "image exceeds MaxBytes")
	if !ok {
		return
	}
	cfg, format, ok := p.checkHeader(w, src, "source is not a decodable png or jpeg")
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "image/"+format)
	w.Header().Set("X-Image-Format", format)
	w.Header().Set("X-Image-Width", fmt.Sprint(cfg.Width))
	w.Header().Set("X-Image-Height", fmt.Sprint(cfg.Height))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store, max-age=0")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(src)
}

func (p *Plugin) handleUpload(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapUploadImages) {
		pluginhost.WriteCapabilityDenied(w, CapUploadImages)
		return
	}
	if p.uploadHandler == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_UPLOAD", "no upload handler configured (supply WithUploadHandler)")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, p.maxBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", err.Error())
		return
	}
	if len(body) == 0 {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "empty upload body")
		return
	}
	cfg, format, ok := p.checkHeader(w, body, "upload is not a decodable png or jpeg")
	if !ok {
		return
	}
	id, err := p.uploadHandler(r.Context(), UploadRequest{
		Bytes: body, Format: format, Width: cfg.Width, Height: cfg.Height,
	})
	if err != nil {
		writeHandlerErr(w, "E_UPLOAD", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (p *Plugin) handleSave(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:write") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	if p.saveHandler == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", "no save handler configured")
		return
	}
	body, doc, ok := decodeDocEnvelope(w, r)
	if !ok {
		return
	}
	req := SaveRequest{
		DocID: body.DocID, Doc: doc, DocJSON: canonicalDocJSON(body.Doc),
		SchemaVersion: body.SchemaVersion, Rev: body.Rev,
	}
	if err := p.saveHandler(r.Context(), req); err != nil {
		writeHandlerErr(w, "E_SAVE", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "docId": req.DocID})
}

func (p *Plugin) handleExport(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:write") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	if p.exportHandler == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_EXPORT", "no export handler configured (supply WithExportHandler)")
		return
	}
	body, doc, ok := decodeDocEnvelope(w, r)
	if !ok {
		return
	}
	src, ok := p.resolveSource(w, r, doc.Src.Ref, "unknown image id "+doc.Src.Ref, "source image exceeds MaxBytes")
	if !ok {
		return
	}
	out, err := renderDoc(src, doc, strings.ToLower(doc.Src.SHA256), p.jpegQuality)
	if err != nil {
		writeRenderErr(w, err)
		return
	}
	if int64(len(out.Bytes)) > p.maxBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", "produced image exceeds MaxBytes")
		return
	}
	url, err := p.exportHandler(r.Context(), ExportRequest{
		DocID: body.DocID, Doc: doc, Bytes: out.Bytes, Format: out.Format,
		Width: out.Width, Height: out.Height, SHA256: out.SHA256, Report: out.Report,
	})
	if err != nil {
		writeHandlerErr(w, "E_EXPORT", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"url": url, "format": out.Format, "width": out.Width, "height": out.Height,
		"bytes": len(out.Bytes), "sha256": out.SHA256, "report": out.Report, "verify": out.Report.Pass,
	})
}

func (p *Plugin) resolveSource(w http.ResponseWriter, r *http.Request, id, notFoundMsg, tooLargeMsg string) ([]byte, bool) {
	src, err := p.source(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_DOC", err.Error())
		return nil, false
	}
	if len(src) == 0 {
		writeJSONError(w, http.StatusNotFound, "E_NOT_FOUND", notFoundMsg)
		return nil, false
	}
	if int64(len(src)) > p.maxBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", tooLargeMsg)
		return nil, false
	}
	return src, true
}

func (p *Plugin) checkHeader(w http.ResponseWriter, raw []byte, badFmtMsg string) (image.Config, string, bool) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format == "" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "E_BAD_FORMAT", badFmtMsg)
		return image.Config{}, "", false
	}
	if format == "jpg" {
		format = "jpeg"
	}
	if cfg.Width > p.maxDim || cfg.Height > p.maxDim || cfg.Width*cfg.Height > p.maxPixels {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE",
			fmt.Sprintf("image is %d×%d; exceeds the dimension or pixel cap", cfg.Width, cfg.Height))
		return image.Config{}, "", false
	}
	return cfg, format, true
}

func decodeDocEnvelope(w http.ResponseWriter, r *http.Request) (docEnvelope, Doc, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxEnvelopeBytes)
	var body docEnvelope
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", err.Error())
		return body, Doc{}, false
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if body.SchemaVersion == "" {
		body.SchemaVersion = SchemaVersion
	}
	var doc Doc
	if len(body.Doc) > 0 && !bytes.Equal(body.Doc, []byte("null")) {
		if err := json.Unmarshal(body.Doc, &doc); err != nil {
			writeJSONError(w, http.StatusBadRequest, "E_BAD_DOC", "doc does not decode as imageedit-v1: "+err.Error())
			return body, Doc{}, false
		}
	}
	if err := ValidateDoc(doc); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_DOC", err.Error())
		return body, Doc{}, false
	}
	return body, doc, true
}

func writeHandlerErr(w http.ResponseWriter, code string, err error) {
	if errors.Is(err, ErrConflict) {
		writeJSONError(w, http.StatusConflict, "E_CONFLICT", err.Error())
		return
	}
	writeJSONError(w, http.StatusInternalServerError, code, err.Error())
}

func writeRenderErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrTooLarge):
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", err.Error())
	case errors.Is(err, ErrSrcMismatch):
		writeJSONError(w, http.StatusBadRequest, "E_SRC_MISMATCH", "the image changed since this doc was authored — reload and re-apply")
	case errors.Is(err, ErrRedactionLeak):
		writeJSONError(w, http.StatusInternalServerError, "E_REDACT_VERIFY", "redaction verification failed; no bytes were released")
	case errors.Is(err, ErrBadDoc), errors.Is(err, ErrCropOutside), errors.Is(err, ErrUnsupportedFormat):
		writeJSONError(w, http.StatusBadRequest, "E_BAD_DOC", err.Error())
	default:
		writeJSONError(w, http.StatusInternalServerError, "E_RENDER", err.Error())
	}
}

func canonicalDocJSON(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	return trimmed
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	v := map[string]string{"error": code}
	if message != "" {
		v["message"] = message
	}
	writeJSON(w, status, v)
}

func digestHex(b []byte) string {
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum)
}
