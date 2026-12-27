package calendar

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const maxEnvelopeBytes = 64 << 10

type occurrencesBody struct {
	DocID string `json:"docId"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// MoveRequest is one move intent from the frame.
type MoveRequest struct {
	DocID       string `json:"docId"`
	EventID     string `json:"eventId"`
	Date        string `json:"date"`
	DayDelta    int    `json:"dayDelta"`
	MinuteDelta int    `json:"minuteDelta"`
}

// SaveRequest is the decoded POST /save envelope.
type SaveRequest struct {
	DocID         string `json:"docId"`
	DocJSON       string `json:"doc"`
	SchemaVersion string `json:"schemaVersion"`
}

func (p *Plugin) handleOccurrences(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapDocRead) {
		pluginhost.WriteCapabilityDenied(w, CapDocRead)
		return
	}
	var body occurrencesBody
	if !decodeEnvelope(w, r, &body) {
		return
	}
	from, err := parseWallDate(body.From)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_RANGE", "from: "+err.Error())
		return
	}
	to, err := parseWallDate(body.To)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_RANGE", "to: "+err.Error())
		return
	}
	if to.before(from) {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_RANGE", "to precedes from")
		return
	}
	if to.daysFrom(from) > maxRangeDays {
		writeJSONError(w, http.StatusBadRequest, "E_RANGE_TOO_LARGE",
			fmt.Sprintf("window is %d days; the cap is %d", to.daysFrom(from)+1, maxRangeDays))
		return
	}
	events, err := p.events(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SOURCE", err.Error())
		return
	}
	if len(events) > maxEventsWarn {
		writeJSONError(w, http.StatusBadRequest, "E_SOURCE_TOO_LARGE",
			fmt.Sprintf("events source returned %d events (cap %d)", len(events), maxEventsWarn))
		return
	}
	win, err := buildOccurrences(events, p.currentOverrides(), from, to)
	if err != nil {
		writeJSONError(w, http.StatusUnprocessableEntity, "E_BAD_EVENT", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, win)
}

func (p *Plugin) handleMove(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapDocWrite) {
		pluginhost.WriteCapabilityDenied(w, CapDocWrite)
		return
	}
	var req MoveRequest
	if !decodeEnvelope(w, r, &req) {
		return
	}
	if req.EventID == "" || req.Date == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_MOVE", "eventId and date are required")
		return
	}
	if _, err := parseWallDate(req.Date); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_MOVE", "date: "+err.Error())
		return
	}
	if req.DayDelta > maxMoveDays || req.DayDelta < -maxMoveDays {
		writeJSONError(w, http.StatusBadRequest, "E_DELTA_OUT_OF_RANGE", fmt.Sprintf("dayDelta %d outside ±%d", req.DayDelta, maxMoveDays))
		return
	}
	if req.MinuteDelta > maxMoveMinutes || req.MinuteDelta < -maxMoveMinutes {
		writeJSONError(w, http.StatusBadRequest, "E_DELTA_OUT_OF_RANGE", fmt.Sprintf("minuteDelta %d outside ±%d", req.MinuteDelta, maxMoveMinutes))
		return
	}
	events, err := p.events(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SOURCE", err.Error())
		return
	}
	var ev *Event
	for i := range events {
		if events[i].ID == req.EventID {
			e := events[i]
			ev = &e
			break
		}
	}
	if ev == nil {
		writeJSONError(w, http.StatusNotFound, "E_NO_EVENT", "no event "+req.EventID)
		return
	}
	if err := ValidateEvent(*ev); err != nil {
		writeJSONError(w, http.StatusUnprocessableEntity, "E_BAD_EVENT", err.Error())
		return
	}
	res, err := applyMove(*ev, p.currentOverrides(), req, events)
	if err != nil {
		writeJSONError(w, http.StatusUnprocessableEntity, "E_BAD_MOVE", err.Error())
		return
	}
	if err := p.moveHandler(r.Context(), res.Override); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_MOVE_PERSIST", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (p *Plugin) handleSave(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapDocWrite) {
		pluginhost.WriteCapabilityDenied(w, CapDocWrite)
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
	docRaw := body.Doc
	if len(docRaw) > 0 && docRaw[0] == '"' {
		var s string
		if json.Unmarshal(docRaw, &s) == nil {
			docRaw = []byte(s)
		}
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	doc, err := normalizeDoc(docRaw)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_DOC", err.Error())
		return
	}
	canonical, err := json.Marshal(doc)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_BAD_DOC", err.Error())
		return
	}
	if err := p.saveHandler(r.Context(), SaveRequest{DocID: body.DocID, DocJSON: string(canonical), SchemaVersion: SchemaVersion}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_SAVE", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func decodeEnvelope(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxEnvelopeBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", err.Error())
		return false
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		msg := "trailing data after the JSON value"
		if err != nil {
			msg = err.Error()
		}
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", msg)
		return false
	}
	return true
}

func decodeStrict(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}
