package formbuilder

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const maxEnvelopeBytes int64 = 64 << 10

func (p *Plugin) handleSave(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:write") {
		pluginhost.WriteCapabilityDenied(w, "document:write")
		return
	}
	if p.saveHandler == nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", "schema persistence is not wired (supply WithSaveHandler)")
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
			writeJSONError(w, http.StatusBadRequest, ErrBadJSON, err.Error())
			return
		}
	}
	if err := ValidateDoc(&doc); err != nil {
		if se, ok := err.(*SchemaError); ok {
			writeJSONError(w, http.StatusBadRequest, se.Code, se.Message)
		} else {
			writeJSONError(w, http.StatusBadRequest, ErrBadRule, err.Error())
		}
		return
	}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", err.Error())
		return
	}
	if err := p.saveHandler(r.Context(), SaveRequest{
		DocID: body.DocID, Doc: doc, DocJSON: string(docJSON), SchemaVersion: body.SchemaVersion,
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "docId": body.DocID, "fields": len(doc.Fields), "rules": doc.RuleCount(),
	})
}

func decodeEnvelope(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxEnvelopeBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeJSONError(w, http.StatusBadRequest, ErrBadJSON, err.Error())
		return false
	}
	rest, err := io.ReadAll(io.MultiReader(dec.Buffered(), r.Body))
	if err != nil || len(bytes.TrimSpace(rest)) > 0 {
		writeJSONError(w, http.StatusBadRequest, ErrBadJSON, "trailing data after the JSON value")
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
