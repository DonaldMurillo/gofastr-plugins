package main

import (
	"context"
	"strconv"
	"sync"
	"time"

	whiteboard "github.com/DonaldMurillo/gofastr-plugins/whiteboard"
)

var wbPalette = []string{
	"oklch(0.82 0.155 78)", "oklch(0.72 0.13 250)", "oklch(0.75 0.14 150)",
	"oklch(0.72 0.15 350)", "oklch(0.74 0.13 300)", "oklch(0.80 0.12 200)",
}

const (
	wbQueueLen     = 64
	wbHistoryBytes = 32 << 20
	wbPingEvery    = 15 * time.Second
)

type wbHubEvent struct {
	kind, pid, color string
	x, y             float64
	down             bool
	count            int
	data             []byte
}
type wbSubscriber struct {
	pid, color string
	queue      chan wbHubEvent
	closed     bool
}
type wbRoom struct {
	history    [][]byte
	historyLen int
	subs       []*wbSubscriber
}
type whiteboardHub struct {
	mu     sync.Mutex
	rooms  map[string]*wbRoom
	pidSeq int
}

func newWhiteboardHub() *whiteboardHub { return &whiteboardHub{rooms: map[string]*wbRoom{}} }

func (h *whiteboardHub) room(id string) *wbRoom {
	r, ok := h.rooms[id]
	if !ok {
		r = &wbRoom{}
		h.rooms[id] = r
	}
	return r
}

func (h *whiteboardHub) Subscribe(ctx context.Context, roomID string, yield func(whiteboard.RoomEvent) error) error {
	h.mu.Lock()
	r := h.room(roomID)
	h.pidSeq++
	pid, color := "p-"+strconv.Itoa(h.pidSeq), wbPalette[(h.pidSeq-1)%len(wbPalette)]
	sub := &wbSubscriber{pid: pid, color: color, queue: make(chan wbHubEvent, wbQueueLen)}
	r.subs = append(r.subs, sub)
	count := len(r.subs)
	replay := append([][]byte(nil), r.history...)
	for _, other := range r.subs {
		if other != sub {
			h.offer(other, wbHubEvent{kind: whiteboard.EventParticipants, count: count})
		}
	}
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		for i, s := range r.subs {
			if s == sub {
				r.subs = append(r.subs[:i], r.subs[i+1:]...)
				break
			}
		}
		if !sub.closed {
			sub.closed = true
			close(sub.queue)
		}
		for _, other := range r.subs {
			h.offer(other, wbHubEvent{kind: whiteboard.EventParticipants, count: len(r.subs)})
		}
		if len(r.subs) == 0 && r.historyLen == 0 {
			delete(h.rooms, roomID)
		}
		h.mu.Unlock()
	}()

	if err := yield(whiteboard.RoomEvent{Kind: whiteboard.EventHello, PID: pid, Color: color, Count: count}); err != nil {
		return err
	}
	for _, u := range replay {
		if err := yield(whiteboard.RoomEvent{Kind: whiteboard.EventSync, Update: u}); err != nil {
			return err
		}
	}
	ping := time.NewTicker(wbPingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ping.C:
			if err := yield(whiteboard.RoomEvent{Kind: whiteboard.EventPing}); err != nil {
				return err
			}
		case ev, ok := <-sub.queue:
			if !ok {
				return nil
			}
			if err := yield(whiteboard.RoomEvent{Kind: ev.kind, PID: ev.pid, Color: ev.color, X: ev.x, Y: ev.y, Down: ev.down, Count: ev.count, Update: ev.data}); err != nil {
				return err
			}
		}
	}
}

func (h *whiteboardHub) Publish(_ context.Context, roomID, fromPID string, ev whiteboard.RoomEvent) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.room(roomID)
	switch ev.Kind {
	case whiteboard.EventSync:
		if r.historyLen+len(ev.Update) > wbHistoryBytes {
			return errRoomFull
		}
		u := append([]byte(nil), ev.Update...)
		r.history = append(r.history, u)
		r.historyLen += len(u)
		h.fanOut(r, fromPID, wbHubEvent{kind: ev.Kind, pid: fromPID, data: u})
	case whiteboard.EventPresence:
		var color string
		for _, s := range r.subs {
			if s.pid == fromPID {
				color = s.color
				break
			}
		}
		h.fanOut(r, fromPID, wbHubEvent{kind: ev.Kind, pid: fromPID, color: color, x: ev.X, y: ev.Y, down: ev.Down})
	default:
		return errBadKind
	}
	return nil
}

func (h *whiteboardHub) fanOut(r *wbRoom, fromPID string, ev wbHubEvent) {
	kept := r.subs[:0]
	for _, s := range r.subs {
		if s.pid == fromPID {
			kept = append(kept, s)
			continue
		}
		if s.closed {
			continue
		}
		select {
		case s.queue <- ev:
			kept = append(kept, s)
		default:
			s.closed = true
			close(s.queue)
		}
	}
	r.subs = kept
}

func (h *whiteboardHub) offer(s *wbSubscriber, ev wbHubEvent) {
	if s.closed {
		return
	}
	select {
	case s.queue <- ev:
	default:
	}
}

type wbHubError string

func (e wbHubError) Error() string { return string(e) }

const (
	errRoomFull = wbHubError("room history cap reached (32 MiB) — start a new room")
	errBadKind  = wbHubError("hub publishes only sync/presence events")
)
