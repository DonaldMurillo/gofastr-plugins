package logstream

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
)

// handlers.go implements the single RPC route (protocol-v1.md §10):
//
//	GET /stream?after=N   the NDJSON line stream   (gate stream:read)
//
// One NDJSON record per line: {"seq":N,"text":"…"} — the record's `text`
// carries ANSI escapes intact (json.Marshal escapes any embedded newline, so
// the framing is always safe); the record ends at the physical newline.
//
// pluginhost.Allow is a capability gate, NOT authentication: it passes for
// anonymous callers (and for unscoped sessions it is bounded only by the
// plugin's grant set). A host exposing a SENSITIVE source must therefore
// check the session inside its own SourceFunc — see the package doc and
// docs/logstream.md.
//
// The route is read-only and fail-closed by construction: no handler state
// is mutated, and an unwired source cannot occur (New panics without
// WithSource), so there is no nil-handler path to guard here.

const (
	// maxLineBytes bounds one line before it crosses: a source that yields
	// unbounded "lines" (a concatenated log dump, say) must not be able to
	// stall the bridge with one giant record. Truncation is the honest
	// option — the alternative (rejecting the stream) kills the tail.
	maxLineBytes = 8192

	// stallWriteTimeout bounds one yield when the consumer stops reading:
	// a dead client (socket open, nobody home) would otherwise pin the
	// source goroutine forever. The request context cancels on clean
	// disconnects; this deadline catches the unclean ones.
	stallWriteTimeout = 10 * time.Second

	// Coalescing stream writer thresholds: batch burst traffic into ~4 KiB /
	// 24-line flushes while keeping quiet live tails within 10 ms latency.
	streamBufSize       = 8192
	streamFlushBytes    = 4096
	streamFlushLines    = 24
	streamFlushDelay    = 10 * time.Millisecond
	deadlineRefreshStep = time.Second
)

// stallTimeout is a var so tests can shrink it (a 10 s real-world stall is
// correct; a 10 s test is slow).
var stallTimeout = stallWriteTimeout

var lineSanitizer = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ")

// streamWriter batches NDJSON writes through a bufio.Writer and flushes when
// the buffer reaches 4 KiB, 24 lines, or after a 10 ms idle timer. All access
// is serialized by mu so the background timer can never race with yield or
// touch the ResponseWriter after handleStream returns.
type streamWriter struct {
	mu                sync.Mutex
	bw                *bufio.Writer
	flusher           http.Flusher
	rc                *http.ResponseController
	deadlineSupported bool
	refreshInterval   time.Duration
	lastDeadline      time.Time
	encBuf            bytes.Buffer
	enc               *json.Encoder
	pendingLines      int
	timer             *time.Timer
	timerArmed        bool
	flushErr          error
	closed            bool
}

func newStreamWriter(w http.ResponseWriter, flusher http.Flusher) *streamWriter {
	rc := http.NewResponseController(w)
	now := time.Now()
	deadlineSupported := rc.SetWriteDeadline(now.Add(stallTimeout)) == nil
	refreshInterval := deadlineRefreshStep
	if half := stallTimeout / 2; half > 0 && half < refreshInterval {
		refreshInterval = half
	}
	sw := &streamWriter{
		bw:                bufio.NewWriterSize(w, streamBufSize),
		flusher:           flusher,
		rc:                rc,
		deadlineSupported: deadlineSupported,
		refreshInterval:   refreshInterval,
		lastDeadline:      now,
	}
	sw.encBuf.Grow(256)
	sw.enc = json.NewEncoder(&sw.encBuf)
	return sw
}

func (sw *streamWriter) refreshDeadlineLocked() error {
	if !sw.deadlineSupported {
		return nil
	}
	now := time.Now()
	if now.Sub(sw.lastDeadline) < sw.refreshInterval {
		return nil
	}
	if err := sw.rc.SetWriteDeadline(now.Add(stallTimeout)); err != nil {
		return err
	}
	sw.lastDeadline = now
	return nil
}

func (sw *streamWriter) flushLocked() error {
	if sw.bw.Buffered() == 0 {
		return nil
	}
	if err := sw.refreshDeadlineLocked(); err != nil {
		return err
	}
	if err := sw.bw.Flush(); err != nil {
		return err
	}
	sw.flusher.Flush()
	sw.pendingLines = 0
	return nil
}

// appendFastJSONLine writes {"seq":N,"text":"..."}\n matching encoding/json
// byte-for-byte for ASCII + ANSI ESC text without reflection or heap allocs.
// Returns (dst, false) when non-ASCII or uncommon control bytes require the
// standard json.Encoder fallback.
func appendFastJSONLine(dst []byte, line Line) ([]byte, bool) {
	dst = append(dst, `{"seq":`...)
	dst = strconv.AppendUint(dst, line.Seq, 10)
	dst = append(dst, `,"text":"`...)
	s := line.Text
	last := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c < 0x7f && c != '"' && c != '\\' && c != '<' && c != '>' && c != '&' {
			continue
		}
		var esc string
		switch c {
		case '"':
			esc = `\"`
		case '\\':
			esc = `\\`
		case '\t':
			esc = `\t`
		case '\x1b':
			esc = `\u001b`
		case '<':
			esc = `\u003c`
		case '>':
			esc = `\u003e`
		case '&':
			esc = `\u0026`
		default:
			return dst[:0], false
		}
		if i > last {
			dst = append(dst, s[last:i]...)
		}
		dst = append(dst, esc...)
		last = i + 1
	}
	if last < len(s) {
		dst = append(dst, s[last:]...)
	}
	dst = append(dst, "\"}\n"...)
	return dst, true
}

func (sw *streamWriter) encodeLineLocked(line Line) ([]byte, error) {
	raw := sw.encBuf.AvailableBuffer()
	if out, ok := appendFastJSONLine(raw, line); ok {
		return out, nil
	}
	sw.encBuf.Reset()
	if err := sw.enc.Encode(line); err != nil {
		return nil, err
	}
	return sw.encBuf.Bytes(), nil
}

func (sw *streamWriter) writeLine(line Line) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()

	if sw.flushErr != nil {
		return sw.flushErr
	}
	rec, err := sw.encodeLineLocked(line)
	if err != nil {
		return err
	}
	// If this write will trigger an underlying bufio flush, make sure the
	// socket write deadline has been refreshed first.
	if sw.bw.Buffered()+len(rec) >= streamBufSize {
		if err := sw.refreshDeadlineLocked(); err != nil {
			return err
		}
	}
	if _, err := sw.bw.Write(rec); err != nil {
		return err
	}
	sw.pendingLines++
	if sw.bw.Buffered() >= streamFlushBytes || sw.pendingLines >= streamFlushLines {
		if sw.timerArmed {
			sw.timer.Stop()
			sw.timerArmed = false
		}
		return sw.flushLocked()
	}
	if !sw.timerArmed {
		if sw.timer == nil {
			sw.timer = time.AfterFunc(streamFlushDelay, sw.onFlushTimer)
		} else {
			sw.timer.Reset(streamFlushDelay)
		}
		sw.timerArmed = true
	}
	return nil
}

func (sw *streamWriter) onFlushTimer() {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.timerArmed = false
	if sw.closed || sw.bw.Buffered() == 0 {
		return
	}
	if err := sw.flushLocked(); err != nil && sw.flushErr == nil {
		sw.flushErr = err
	}
}

func (sw *streamWriter) close() {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	sw.closed = true
	if sw.timer != nil {
		sw.timer.Stop()
		sw.timerArmed = false
	}
	if sw.flushErr == nil && sw.bw.Buffered() > 0 {
		_ = sw.flushLocked()
	}
}

// handleStream implements GET StreamURL: it gates on stream:read, then hands
// the connection to the host's source, which pushes lines until the consumer
// goes away. The response is chunked NDJSON with bounded coalescing — bursts
// batch into 4 KiB / 24-line flushes while quiet tails flush within 10 ms.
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
	// Disable proxy buffering (nginx and friends): a buffered "stream" is a
	// batch job, and it would silently break the push contract.
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush() // ship headers before the first line blocks on the source

	sw := newStreamWriter(w, flusher)
	defer sw.close()

	_ = p.source(r.Context(), after, func(line Line) error {
		if line.Seq <= after {
			// The contract says the source filters; enforcing it here too
			// costs nothing and keeps reconnect replay exact.
			return nil
		}
		line.Text = sanitizeLine(line.Text)
		return sw.writeLine(line)
	})
	// A cancelled context is the normal disconnect path, not an error; the
	// yield-error cases (dead client, stalled consumer) have no response
	// left to report — the stream just ends.
}

// parseAfter reads ?after=N — the last sequence number the frame
// acknowledged, sent on (re)connect so replay resumes exactly.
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

// sanitizeLine enforces the line contract before the text crosses: the
// stream is LINE-oriented, so embedded newlines/CRs become spaces (they
// would otherwise render as fake multi-line entries and skew the frame's
// scrollback accounting), and overlong lines are truncated at the byte
// bound. ANSI escapes are preserved untouched.
func sanitizeLine(text string) string {
	if strings.ContainsAny(text, "\r\n") {
		text = lineSanitizer.Replace(text)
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
