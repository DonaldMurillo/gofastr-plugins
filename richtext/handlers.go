package richtext

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/DonaldMurillo/gofastr/core/textsafe"
)

const (
	maxSaveBytes   = 4 << 20
	maxUploadBytes = 12 << 20
)

func (p *Plugin) handleSave(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:write") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSaveBytes)
	var body struct {
		DocID         string          `json:"docId"`
		Doc           json.RawMessage `json:"doc"`
		Markdown      string          `json:"markdown"`
		SchemaVersion string          `json:"schemaVersion"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", err.Error())
		return
	}
	if body.SchemaVersion == "" {
		body.SchemaVersion = SchemaVersion
	}
	docJSON := string(body.Doc)
	if len(body.Doc) == 0 || docJSON == "null" {
		docJSON = ""
	}
	req := SaveRequest{DocID: body.DocID, DocJSON: docJSON, Markdown: body.Markdown, SchemaVersion: body.SchemaVersion}
	if err := p.saveHandler(r.Context(), req); err != nil {
		if errors.Is(err, ErrConflict) {
			writeJSONError(w, http.StatusConflict, "E_CONFLICT", err.Error())
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "docId": req.DocID})
}

func (p *Plugin) handleUpload(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "upload:images") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "E_TOO_LARGE", err.Error())
		return
	}
	sniffed := http.DetectContentType(data)
	if !strings.HasPrefix(sniffed, "image/") {
		writeJSONError(w, http.StatusUnsupportedMediaType, "E_NOT_IMAGE", "upload body is not an image")
		return
	}
	name := r.Header.Get("X-Upload-Name")
	if !textsafe.Storable(name) {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_NAME", "upload name is not valid UTF-8 text")
		return
	}
	res, err := p.uploadHandler(r.Context(), UploadRequest{Name: name, Type: sniffed, Bytes: data})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_UPLOAD", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": res.URL})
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
