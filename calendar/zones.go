package calendar

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "time/tzdata"
)

var zoneNameRE = regexp.MustCompile(`^[A-Za-z0-9_+\-]+(/[A-Za-z0-9_+\-]+)*$`)

func loadZone(name string) (*time.Location, error) {
	if !zoneNameRE.MatchString(name) || len(name) > 64 {
		return nil, fmt.Errorf("zone %q is not an IANA name", name)
	}
	if name == "Local" || strings.HasPrefix(name, "/") {
		return nil, fmt.Errorf("zone %q is not allowed (server-local zones are a silent guess)", name)
	}
	return time.LoadLocation(name)
}

type resolution string

const (
	resExact     resolution = "exact"
	resAmbiguous resolution = "ambiguous"
	resGap       resolution = "gap"
)

func resolveWall(w wall, loc *time.Location) (time.Time, resolution) {
	nominal := w.t()
	offs := map[int]bool{}
	for _, d := range [3]time.Duration{-48 * time.Hour, 0, 48 * time.Hour} {
		_, off := nominal.Add(d).In(loc).Zone()
		offs[off] = true
	}
	var valid []time.Time
	minOff := 1 << 30
	for off := range offs {
		if off < minOff {
			minOff = off
		}
		u := nominal.Add(-time.Duration(off) * time.Second)
		if _, off2 := u.In(loc).Zone(); off2 == off {
			valid = append(valid, u.UTC())
		}
	}
	sort.Slice(valid, func(i, j int) bool { return valid[i].Before(valid[j]) })
	switch len(valid) {
	case 0:
		return nominal.Add(-time.Duration(minOff) * time.Second).UTC(), resGap
	case 1:
		return valid[0], resExact
	default:
		return valid[0], resAmbiguous
	}
}

func zoneAt(t time.Time, loc *time.Location) (string, int) {
	abbr, off := t.In(loc).Zone()
	return abbr, off / 60
}

func transitionsInRange(loc *time.Location, from, to wall) []Transition {
	var out []Transition
	start, end := from.atMidnight().t().Add(-14*time.Hour), to.endOfDay().t().Add(14*time.Hour)
	for lo := start; lo.Before(end); {
		_, offLo := lo.In(loc).Zone()
		hi := lo.Add(24 * time.Hour)
		if _, offHi := hi.In(loc).Zone(); offLo == offHi {
			lo = hi
			continue
		}
		low, high := lo, hi
		for high.Sub(low) > time.Minute {
			mid := low.Add(high.Sub(low) / 2 / time.Minute * time.Minute)
			if _, om := mid.In(loc).Zone(); om == offLo {
				low = mid
			} else {
				high = mid
			}
		}
		_, offBefore := high.Add(-time.Minute).In(loc).Zone()
		_, offAfter := high.In(loc).Zone()
		deltaMin := (offAfter - offBefore) / 60
		localWall := high.In(loc)
		tr := Transition{
			Date:         localWall.Format(wallDateLayout),
			InstantUTC:   high.UTC().Format(time.RFC3339),
			WallFrom:     wallFromTime(localWall).addMinutes(-deltaMin).t().Format("15:04"),
			WallTo:       localWall.Format("15:04"),
			DeltaMinutes: deltaMin,
			Kind:         "back",
		}
		if deltaMin > 0 {
			tr.Kind = "forward"
		}
		if d, err := parseWallDate(tr.Date); err == nil && !d.before(from) && d.before(to.addDays(1)) {
			out = append(out, tr)
		}
		lo = high
	}
	return out
}

func dstNote(field string, w wall, res resolution, tr *Transition, resolved wall) string {
	switch res {
	case resGap:
		return fmt.Sprintf("%s %s on %s does not exist (clocks jump %s→%s, %s); resolved to %s",
			field, w.t().Format("15:04"), w.dateStr(), tr.WallFrom, tr.WallTo, tr.deltaText(), resolved.String())
	case resAmbiguous:
		return fmt.Sprintf("%s %s on %s occurs twice (clocks fall back %s→%s, %s); using the first",
			field, w.t().Format("15:04"), w.dateStr(), tr.WallFrom, tr.WallTo, tr.deltaText())
	}
	return ""
}

func (t Transition) deltaText() string {
	m, sign := t.DeltaMinutes, "+"
	if m < 0 {
		m, sign = -m, "−"
	}
	if m%60 == 0 {
		return fmt.Sprintf("%s%dh", sign, m/60)
	}
	return fmt.Sprintf("%s%dh%02dm", sign, m/60, m%60)
}

func transitionForWall(trs []Transition, w wall, res resolution) *Transition {
	d0, d1 := w.dateStr(), w.addDays(1).dateStr()
	for i := range trs {
		tr := &trs[i]
		if (tr.Date == d0 || tr.Date == d1) && ((res == resGap && tr.Kind == "forward") || (res == resAmbiguous && tr.Kind == "back")) {
			return tr
		}
	}
	return nil
}
