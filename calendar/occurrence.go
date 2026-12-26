package calendar

import (
	"fmt"
	"maps"
	"sort"
	"time"
)

type occurrenceWindow struct {
	Occurrences []Occurrence `json:"occurrences"`
	Conflicts   [][2]string  `json:"conflicts"`
	Transitions []Transition `json:"transitions"`
	Zone        string       `json:"zone"`
	From        string       `json:"from"`
	To          string       `json:"to"`
}

func parseEventBounds(ev Event) (startW, endW wall, duration int, err error) {
	if startW, err = parseWallAuto(ev.Start); err != nil {
		return wall{}, wall{}, 0, err
	}
	if ev.AllDay {
		endW, err = parseWallDate(ev.End)
	} else {
		endW, err = parseWall(ev.End)
		duration = endW.minutesFrom(startW)
	}
	return startW, endW, duration, err
}

func applyOverride(ev Event, overrides map[overrideKey]Override, identityDate string, start, end wall, dur int) (wall, int, wall, bool) {
	ov, ok := overrides[overrideKey{ev.ID, identityDate}]
	if !ok {
		return start, dur, end, false
	}
	if ov.Start != "" {
		if s, err := parseWallAuto(ov.Start); err == nil {
			start = s
		}
	}
	if ov.End != "" {
		if e, err := parseWallAuto(ov.End); err == nil {
			if ev.AllDay {
				end = e
			} else {
				dur = max(0, e.minutesFrom(start))
			}
		}
	}
	return start, dur, end, true
}

func buildOccurrences(events []Event, overrides map[overrideKey]Override, from, to wall) (*occurrenceWindow, error) {
	loc0, zoneName := time.UTC, ""
	if len(events) > 0 {
		if loc, err := loadZone(events[0].Zone); err == nil {
			loc0, zoneName = loc, events[0].Zone
		}
	}
	trs := transitionsInRange(loc0, from, to)
	horizon := to.addDays(maxMoveDays + 2)
	var occs []Occurrence

	for _, ev := range events {
		if err := ValidateEvent(ev); err != nil {
			return nil, err
		}
		loc, err := loadZone(ev.Zone)
		if err != nil {
			return nil, err
		}
		eventTrs := trs
		if ev.Zone != zoneName {
			eventTrs = transitionsInRange(loc, from, to)
		}
		startW, endW, duration, err := parseEventBounds(ev)
		if err != nil {
			return nil, err
		}
		visit := func(instanceStart wall) bool {
			idDate := instanceStart.dateStr()
			effStart, effDur, effEnd, exc := applyOverride(ev, overrides, idDate, instanceStart, endW, duration)
			if ev.AllDay {
				if effEnd.before(from) || !effStart.atMidnight().before(to.addDays(1)) {
					return true
				}
			} else if d := effStart.dateStr(); d < from.dateStr() || d > to.dateStr() {
				if !(effStart.before(from.atMidnight()) && effStart.addMinutes(effDur).after(from.atMidnight())) {
					return true
				}
			}
			occs = append(occs, resolveOccurrence(ev, loc, eventTrs, effStart, effDur, effEnd, idDate, exc))
			return true
		}
		if ev.RRule != nil {
			if _, err := enumSeries(ev, horizon, visit); err != nil {
				return nil, err
			}
		} else {
			visit(startW)
		}
	}

	sort.Slice(occs, func(i, j int) bool {
		if occs[i].StartUTC != occs[j].StartUTC {
			return occs[i].StartUTC < occs[j].StartUTC
		}
		return occs[i].ID < occs[j].ID
	})
	computeConflicts(occs)

	return &occurrenceWindow{
		Occurrences: occs,
		Conflicts:   conflictPairsOf(occs),
		Transitions: trs,
		Zone:        zoneName,
		From:        from.dateStr(),
		To:          to.dateStr(),
	}, nil
}

func resolveOccurrence(ev Event, loc *time.Location, trs []Transition, effStart wall, durationMin int, allDayEnd wall, identityDate string, exception bool) Occurrence {
	occ := Occurrence{
		ID: ev.ID + "/" + identityDate, EventID: ev.ID, Title: ev.Title,
		AllDay: ev.AllDay, Zone: ev.Zone, Recurring: ev.RRule != nil, Exception: exception,
	}
	if ev.AllDay {
		s, _ := resolveWall(effStart.atMidnight(), loc)
		e, _ := resolveWall(allDayEnd.atMidnight(), loc)
		occ.StartUTC, occ.EndUTC = s.UTC().Format(time.RFC3339), e.UTC().Format(time.RFC3339)
		occ.StartWall, occ.EndWall = effStart.dateStr(), allDayEnd.dateStr()
		occ.Days = max(1, allDayEnd.daysFrom(effStart))
		occ.ZoneAbbr, occ.OffsetMin = zoneAt(s, loc)
		return occ
	}
	effEnd := effStart.addMinutes(durationMin)
	s, sRes := resolveWall(effStart, loc)
	e, eRes := resolveWall(effEnd, loc)
	occ.StartUTC, occ.EndUTC = s.UTC().Format(time.RFC3339), e.UTC().Format(time.RFC3339)
	occ.StartWall, occ.EndWall = s.In(loc).Format(wallLayout), e.In(loc).Format(wallLayout)
	occ.ZoneAbbr, occ.OffsetMin = zoneAt(s, loc)
	occ.SpansMidnight = occ.StartWall[:10] != occ.EndWall[:10]
	if sRes != resExact {
		if tr := transitionForWall(trs, effStart, sRes); tr != nil {
			occ.DSTNote = dstNote("start", effStart, sRes, tr, wallFromTime(s.In(loc)))
		}
	} else if eRes != resExact {
		if tr := transitionForWall(trs, effEnd, eRes); tr != nil {
			occ.DSTNote = dstNote("end", effEnd, eRes, tr, wallFromTime(e.In(loc)))
		}
	}
	return occ
}

func computeConflicts(occs []Occurrence) {
	type entry struct {
		start, end time.Time
		occ        *Occurrence
	}
	entries := make([]entry, 0, len(occs))
	for i := range occs {
		s, e1 := time.Parse(time.RFC3339, occs[i].StartUTC)
		e, e2 := time.Parse(time.RFC3339, occs[i].EndUTC)
		if e1 == nil && e2 == nil {
			entries = append(entries, entry{s, e, &occs[i]})
		}
	}
	for i := range entries {
		for j := i + 1; j < len(entries) && entries[j].start.Before(entries[i].end); j++ {
			if entries[i].occ.EventID == entries[j].occ.EventID {
				continue
			}
			a, b := entries[i].occ, entries[j].occ
			a.ConflictIDs = append(a.ConflictIDs, b.ID)
			b.ConflictIDs = append(b.ConflictIDs, a.ID)
		}
	}
}

func conflictPairsOf(occs []Occurrence) [][2]string {
	seen := map[[2]string]bool{}
	out := [][2]string{}
	for _, occ := range occs {
		for _, other := range occ.ConflictIDs {
			pair := [2]string{occ.ID, other}
			if pair[1] < pair[0] {
				pair[0], pair[1] = pair[1], pair[0]
			}
			if !seen[pair] {
				seen[pair] = true
				out = append(out, pair)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	return out
}

func findInstance(ev Event, overrides map[overrideKey]Override, date string) (wall, int, wall, bool, bool) {
	startW, endW, duration, err := parseEventBounds(ev)
	if err != nil {
		return wall{}, 0, wall{}, false, false
	}
	if ev.RRule != nil {
		horizon := startW
		if d, err := parseWallDate(date); err == nil {
			horizon = d.addDays(1)
		}
		found := false
		_, err := enumSeries(ev, horizon, func(c wall) bool {
			if c.dateStr() == date {
				found, startW = true, c
				return false
			}
			return true
		})
		if err != nil || !found {
			return wall{}, 0, wall{}, false, false
		}
	} else if startW.dateStr() != date {
		return wall{}, 0, wall{}, false, false
	}
	s, dur, e, exc := applyOverride(ev, overrides, date, startW, endW, duration)
	return s, dur, e, exc, true
}

func applyMove(ev Event, overrides map[overrideKey]Override, req MoveRequest, events []Event) (*MoveResult, error) {
	curStart, duration, allDayEnd, _, ok := findInstance(ev, overrides, req.Date)
	if !ok {
		return nil, fmt.Errorf("occurrence %s/%s does not exist", ev.ID, req.Date)
	}
	loc, err := loadZone(ev.Zone)
	if err != nil {
		return nil, err
	}
	var newStart, newEnd wall
	if ev.AllDay {
		if req.MinuteDelta != 0 {
			return nil, fmt.Errorf("all-day events move by whole days only")
		}
		newStart, newEnd = curStart.addDays(req.DayDelta), allDayEnd.addDays(req.DayDelta)
	} else {
		newStart = curStart.addDays(req.DayDelta).addMinutes(req.MinuteDelta)
		if inst, res := resolveWall(newStart, loc); res == resGap {
			newStart = wallFromTime(inst.In(loc))
		}
		newEnd = newStart.addMinutes(duration)
	}
	startStr, endStr := newStart.String(), newEnd.String()
	if ev.AllDay {
		startStr, endStr = newStart.dateStr(), newEnd.dateStr()
	}
	ov := Override{EventID: ev.ID, Date: req.Date, Start: startStr, End: endStr}

	winFrom, winTo := newStart.addDays(-1), newStart.addDays(2)
	moved := resolveOccurrence(ev, loc, transitionsInRange(loc, winFrom, winTo), newStart, duration, newEnd, req.Date, true)

	overridden := maps.Clone(overrides)
	if overridden == nil {
		overridden = map[overrideKey]Override{}
	}
	overridden[ov.key()] = ov
	win, err := buildOccurrences(events, overridden, winFrom, winTo)
	if err != nil {
		return nil, err
	}
	for i := range win.Occurrences {
		if win.Occurrences[i].ID == moved.ID {
			moved = win.Occurrences[i]
			break
		}
	}

	requestedWall, actualWall, elapsed, note := req.DayDelta*24*60+req.MinuteDelta, 0, 0, moved.DSTNote
	if w, err := buildOccurrences([]Event{ev}, overrides, curStart.addDays(-1), curStart.addDays(2)); err == nil {
		for _, oldOcc := range w.Occurrences {
			if oldOcc.ID == ev.ID+"/"+req.Date {
				oldStart, _ := time.Parse(time.RFC3339, oldOcc.StartUTC)
				newStartInst, _ := time.Parse(time.RFC3339, moved.StartUTC)
				elapsed = int(newStartInst.Sub(oldStart).Minutes())
				oldW, _ := parseWall(oldOcc.StartWall)
				newW, _ := parseWall(moved.StartWall)
				actualWall = newW.minutesFrom(oldW)
				if note == "" && requestedWall != actualWall && oldOcc.DSTNote != "" {
					note = "the event already sat on a DST boundary: " + oldOcc.DSTNote
				}
				break
			}
		}
	}

	return &MoveResult{
		Occurrence: moved, Override: ov,
		RequestedWallMinutes: requestedWall, ActualWallMinutes: actualWall, ElapsedMinutes: elapsed,
		Zone: ev.Zone, ZoneAbbr: moved.ZoneAbbr, OffsetMinutes: moved.OffsetMin, Note: note,
	}, nil
}

// MoveResult is the server's answer to one move intent.
type MoveResult struct {
	Occurrence           Occurrence `json:"occurrence"`
	Override             Override   `json:"override"`
	RequestedWallMinutes int        `json:"requestedWallMinutes"`
	ActualWallMinutes    int        `json:"actualWallMinutes"`
	ElapsedMinutes       int        `json:"elapsedMinutes"`
	Zone                 string     `json:"zone"`
	ZoneAbbr             string     `json:"zoneAbbr"`
	OffsetMinutes        int        `json:"offsetMinutes"`
	Note                 string     `json:"note,omitempty"`
}
