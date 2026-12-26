package geomap

import (
	"encoding/json"
	"errors"
	"net/http"
)

const maxSaveBytes = 4 << 20

func (p *Plugin) handleSave(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:write") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSaveBytes)
	var body struct {
		DocID         string          `json:"docId"`
		Doc           json.RawMessage `json:"doc"`
		Lat, Lng      float64
		Zoom          float64
		Markers       []mapMarker `json:"markers"`
		SchemaVersion string      `json:"schemaVersion"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", err.Error())
		return
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if body.SchemaVersion == "" {
		body.SchemaVersion = SchemaVersion
	}
	if len(body.Doc) > 0 && string(body.Doc) != "null" && body.Lat == 0 && body.Lng == 0 && body.Zoom == 0 && len(body.Markers) == 0 {
		var d mapDoc
		if json.Unmarshal(body.Doc, &d) == nil {
			body.Lat, body.Lng, body.Zoom, body.Markers = d.Lat, d.Lng, d.Zoom, d.Markers
		}
	}
	req := SaveRequest{
		DocID: body.DocID, Lat: body.Lat, Lng: body.Lng, Zoom: body.Zoom,
		Markers: body.Markers, SchemaVersion: body.SchemaVersion,
	}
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
