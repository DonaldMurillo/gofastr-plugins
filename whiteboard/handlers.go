package whiteboard

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const maxPublishBytes = 1 << 20

func (p *Plugin) handlePublish(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapSyncRoom) {
		pluginhost.WriteCapabilityDenied(w, CapSyncRoom)
		return
	}
	if p.publish == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "E_NO_ROOM_HUB", "sync:room granted but no hub wired")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPublishBytes)
	var body struct {
		DocID, PID, Kind, Update string
		X, Y                     float64
		Down                     bool
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", err.Error())
		return
	}
	if body.DocID == "" {
		body.DocID = defaultDocID
	}
	if body.PID == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "pid is required (assigned via the stream's hello event)")
		return
	}

	var ev RoomEvent
	switch body.Kind {
	case "sync":
		update, err := base64.StdEncoding.DecodeString(body.Update)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "E_BAD_UPDATE", "update must be base64: "+err.Error())
			return
		}
		if len(update) == 0 {
			writeJSONError(w, http.StatusBadRequest, "E_BAD_UPDATE", "update is empty")
			return
		}
		ev = RoomEvent{Kind: EventSync, Update: update}
	case "presence":
		ev = RoomEvent{Kind: EventPresence, PID: body.PID, X: body.X, Y: body.Y, Down: body.Down}
	default:
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", `kind must be "sync" or "presence"`)
		return
	}

	if err := p.publish(r.Context(), body.DocID, body.PID, ev); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "E_PUBLISH", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (p *Plugin) handleStream(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapSyncRoom) {
		pluginhost.WriteCapabilityDenied(w, CapSyncRoom)
		return
	}
	if p.subscribe == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "E_NO_ROOM_HUB", "sync:room granted but no hub wired")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "E_NO_STREAMING", "response writer cannot flush")
		return
	}
	room := r.URL.Query().Get("docId")
	if room == "" {
		room = defaultDocID
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	_ = p.subscribe(r.Context(), room, func(ev RoomEvent) error {
		frame, ok := formatSSEFrame(ev)
		if !ok {
			return nil
		}
		if _, err := w.Write([]byte(frame)); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	})
}

func formatSSEFrame(ev RoomEvent) (string, bool) {
	sseJSON := func(name string, payload any) string {
		data, _ := json.Marshal(payload)
		return "event: " + name + "\ndata: " + string(data) + "\n\n"
	}
	switch ev.Kind {
	case EventHello:
		return sseJSON("hello", map[string]any{"pid": ev.PID, "color": ev.Color, "participants": ev.Count}), true
	case EventSync:
		return "event: sync\ndata: " + base64.StdEncoding.EncodeToString(ev.Update) + "\n\n", true
	case EventPresence:
		return sseJSON("presence", map[string]any{"pid": ev.PID, "color": ev.Color, "x": ev.X, "y": ev.Y, "down": ev.Down}), true
	case EventParticipants:
		return sseJSON("participants", map[string]any{"count": ev.Count}), true
	case EventPing:
		return ": keepalive\n\n", true
	default:
		return "", false
	}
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
