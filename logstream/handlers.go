package logstream

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

const (
	maxLineBytes      = 8192
	stallWriteTimeout = 10 * time.Second
)

var (
	stallTimeout    = stallWriteTimeout
	newlineReplacer = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")
)

func (p *Plugin) handleStream(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapStreamRead) {
		pluginhost.WriteCapabilityDenied(w, CapStreamRead)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "E_NO_STREAMING", "response writer cannot flush")
		return
	}
	after, err := parseAfter(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", err.Error())
		return
	}

	h := w.Header()
	h.Set("Content-Type", "application/x-ndjson; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	rc := http.NewResponseController(w)
	deadlineSupported := rc.SetWriteDeadline(time.Now().Add(stallTimeout)) == nil

	_ = p.source(r.Context(), after, func(line Line) error {
		line.Text = sanitizeLine(line.Text)
		if line.Seq <= after {
			return nil
		}
		buf, err := json.Marshal(line)
		if err != nil {
			return err
		}
		if deadlineSupported {
			if err := rc.SetWriteDeadline(time.Now().Add(stallTimeout)); err != nil {
				return err
			}
		}
		if _, err := w.Write(append(buf, '\n')); err != nil {
			return err
		}
		flusher.Flush()
		return nil
	})
}

func parseAfter(r *http.Request) (uint64, error) {
	raw := r.URL.Query().Get("after")
	if raw == "" {
		return 0, nil
	}
	after, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, errors.New("after must be a non-negative integer")
	}
	return after, nil
}

func sanitizeLine(text string) string {
	if strings.ContainsAny(text, "\r\n") {
		text = newlineReplacer.Replace(text)
	}
	if len(text) > maxLineBytes {
		text = text[:maxLineBytes]
	}
	return text
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	body := map[string]string{"error": code}
	if message != "" {
		body["message"] = message
	}
	_ = json.NewEncoder(w).Encode(body)
}
