package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/logstream"
)

const (
	demoCalmLinesPerSec = 5
	demoFastLinesPerSec = 6000
	demoLogControlPath  = "/demo/logstream/rate"
)

func fastLinesPerSec() int {
	if n, err := strconv.Atoi(os.Getenv("GOFASTR_DEMO_FAST_LPS")); err == nil && n > 0 {
		return n
	}
	return demoFastLinesPerSec
}

var (
	demoLogLevels = [5]struct{ name, ansi string }{
		{"INFO", "\x1b[32m"}, {"WARN", "\x1b[33m"}, {"ERROR", "\x1b[31m"}, {"DEBUG", "\x1b[36m"}, {"TRACE", "\x1b[90m"},
	}
	demoLogServices = [5]string{"api-gateway", "auth-svc", "billing", "search", "worker"}
	demoLogMessages = [7]string{
		"request served", "cache hit for profile", "upstream latency high, retrying",
		"connection pool at 82% capacity", "token refreshed for session", "queue depth draining", "background job completed",
	}
	demoLogs = &demoLogGenerator{rate: demoCalmLinesPerSec}
)

func demoLogLine(n uint64) string {
	lvl := demoLogLevels[n%5]
	return fmt.Sprintf("%02d:%02d:%02d %s%s\x1b[0m %s %s seq=%06d",
		(n/3600)%24, (n/60)%60, n%60, lvl.ansi, lvl.name, demoLogServices[(n*3)%5], demoLogMessages[(n*5)%7], n)
}

type demoLogGenerator struct {
	mu               sync.Mutex
	rate             int
	current          uint64
	history          [1024]logstream.Line
	histLen, histOff int
}

func (g *demoLogGenerator) setRate(rate int) { g.mu.Lock(); g.rate = rate; g.mu.Unlock() }
func (g *demoLogGenerator) rateNow() int     { g.mu.Lock(); defer g.mu.Unlock(); return g.rate }

func (g *demoLogGenerator) next() logstream.Line {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.current++
	line := logstream.Line{Seq: g.current, Text: demoLogLine(g.current)}
	g.history[g.histOff] = line
	g.histOff = (g.histOff + 1) % len(g.history)
	if g.histLen < len(g.history) {
		g.histLen++
	}
	return line
}

func (g *demoLogGenerator) replay(after uint64, yield func(logstream.Line) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i := range g.histLen {
		line := g.history[(g.histOff-g.histLen+i+len(g.history))%len(g.history)]
		if line.Seq > after {
			if err := yield(line); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g *demoLogGenerator) source(ctx context.Context, after uint64, yield func(logstream.Line) error) error {
	if err := g.replay(after, yield); err != nil {
		return err
	}
	for {
		batch, interval := mintSchedule(g.rateNow())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
			for range batch {
				if err := yield(g.next()); err != nil {
					return err
				}
			}
		}
	}
}

func mintSchedule(rate int) (batch int, interval time.Duration) {
	rate = max(rate, 1)
	const minInterval = 5 * time.Millisecond
	if interval = time.Second / time.Duration(rate); interval >= minInterval {
		return 1, interval
	}
	return max(int(minInterval/interval), 1), minInterval
}

func registerDemoLogControlRoute(rt interface {
	Get(string, http.Handler)
	Post(string, http.Handler)
}) {
	rt.Post(demoLogControlPath, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Rate string `json:"rate"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Rate == "" {
			http.Error(w, `{"error":"E_BAD_REQUEST","message":"body must be {\"rate\":\"calm|fast\"}"}`, http.StatusBadRequest)
			return
		}
		switch body.Rate {
		case "calm":
			demoLogs.setRate(demoCalmLinesPerSec)
		case "fast":
			demoLogs.setRate(fastLinesPerSec())
		default:
			http.Error(w, `{"error":"E_BAD_RATE","message":"rate must be calm or fast"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"rate": body.Rate, "linesPerSecond": demoLogs.rateNow()})
	}))
}
