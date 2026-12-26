package calendar

import (
	"fmt"
	"strings"
	"time"
)

type wall struct {
	year  int
	month time.Month
	day   int
	hour  int
	min   int
}

const (
	wallLayout     = "2006-01-02T15:04"
	wallDateLayout = "2006-01-02"
)

func parseWall(s string) (wall, error) {
	t, err := time.ParseInLocation(wallLayout, s, time.UTC)
	if err != nil {
		return wall{}, fmt.Errorf("not a wall datetime (%q, want %q)", s, wallLayout)
	}
	return wallFromTime(t), nil
}

func parseWallDate(s string) (wall, error) {
	t, err := time.ParseInLocation(wallDateLayout, s, time.UTC)
	if err != nil {
		return wall{}, fmt.Errorf("not a wall date (%q, want %q)", s, wallDateLayout)
	}
	return wallFromTime(t), nil
}

func parseWallAuto(s string) (wall, error) {
	if len(s) == len(wallDateLayout) {
		return parseWallDate(s)
	}
	return parseWall(s)
}

func wallFromTime(t time.Time) wall {
	return wall{year: t.Year(), month: t.Month(), day: t.Day(), hour: t.Hour(), min: t.Minute()}
}

func (w wall) t() time.Time           { return time.Date(w.year, w.month, w.day, w.hour, w.min, 0, 0, time.UTC) }
func (w wall) String() string         { return w.t().Format(wallLayout) }
func (w wall) dateStr() string        { return w.t().Format(wallDateLayout) }
func (w wall) weekday() time.Weekday  { return w.t().Weekday() }
func (w wall) before(o wall) bool     { return w.t().Before(o.t()) }
func (w wall) after(o wall) bool      { return o.before(w) }
func (w wall) addDays(n int) wall     { return wallFromTime(w.t().AddDate(0, 0, n)) }
func (w wall) addMinutes(n int) wall  { return wallFromTime(w.t().Add(time.Duration(n) * time.Minute)) }
func (w wall) minutesFrom(o wall) int { return int(w.t().Sub(o.t()).Minutes()) }
func (w wall) daysFrom(o wall) int    { return int(w.t().Sub(o.t()).Hours() / 24) }
func (w wall) atMidnight() wall       { return wall{year: w.year, month: w.month, day: w.day} }
func (w wall) endOfDay() wall         { return w.addDays(1).atMidnight() }

// Doc is the canonical calendar-v1 view-state document.
type Doc struct {
	SchemaVersion string `json:"schemaVersion"`
	View          View   `json:"view"`
}

// View is the live view state.
type View struct {
	Date string `json:"date"`
	Mode string `json:"mode"`
}

// Event is one calendar entry (single occurrence or recurring series).
type Event struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Start  string `json:"start"`
	End    string `json:"end"`
	AllDay bool   `json:"allDay"`
	Zone   string `json:"zone"`
	RRule  *RRule `json:"rrule,omitempty"`
}

// RRule defines the supported recurrence subset (DAILY, WEEKLY, MONTHLY).
type RRule struct {
	Freq     string   `json:"freq"`
	Interval int      `json:"interval,omitempty"`
	Count    int      `json:"count,omitempty"`
	Until    string   `json:"until,omitempty"`
	ByDay    []string `json:"byDay,omitempty"`
}

// Override records a per-instance edit keyed by (EventID, original series Date).
type Override struct {
	EventID string `json:"eventId"`
	Date    string `json:"date"`
	Start   string `json:"start,omitempty"`
	End     string `json:"end,omitempty"`
}

type overrideKey struct{ eventID, date string }

func (o Override) key() overrideKey { return overrideKey{o.EventID, o.Date} }

// Occurrence is one server-resolved instance sent across the bridge.
type Occurrence struct {
	ID            string   `json:"id"`
	EventID       string   `json:"eventId"`
	Title         string   `json:"title"`
	AllDay        bool     `json:"allDay"`
	StartUTC      string   `json:"startUtc"`
	EndUTC        string   `json:"endUtc"`
	StartWall     string   `json:"startWall"`
	EndWall       string   `json:"endWall"`
	Zone          string   `json:"zone"`
	ZoneAbbr      string   `json:"zoneAbbr"`
	OffsetMin     int      `json:"startOffsetMinutes"`
	Recurring     bool     `json:"recurring"`
	Exception     bool     `json:"exception"`
	SpansMidnight bool     `json:"spansMidnight"`
	Days          int      `json:"days"`
	ConflictIDs   []string `json:"conflictIds,omitempty"`
	DSTNote       string   `json:"dstNote,omitempty"`
}

// Transition describes one DST offset boundary inside a requested range.
type Transition struct {
	Date         string `json:"date"`
	InstantUTC   string `json:"instantUtc"`
	WallFrom     string `json:"wallFrom"`
	WallTo       string `json:"wallTo"`
	DeltaMinutes int    `json:"deltaMinutes"`
	Kind         string `json:"kind"`
}

const (
	maxTitleLen    = 200
	maxByDayRules  = 7
	maxEventsWarn  = 5000
	maxRangeDays   = 400
	maxMoveDays    = 366
	maxMoveMinutes = 1440
)

// ValidateEvent checks one event definition and rejects malformed entries loudly.
func ValidateEvent(ev Event) error {
	if ev.ID == "" {
		return fmt.Errorf("event id is empty")
	}
	if len(ev.Title) > maxTitleLen {
		return fmt.Errorf("event %s: title exceeds %d characters", ev.ID, maxTitleLen)
	}
	if _, err := loadZone(ev.Zone); err != nil {
		return fmt.Errorf("event %s: %w", ev.ID, err)
	}
	parse, tag, endMsg := parseWall, "", "is not after start"
	if ev.AllDay {
		parse, tag, endMsg = parseWallDate, " (all-day)", "does not come after start"
	}
	start, err := parse(ev.Start)
	if err != nil {
		return fmt.Errorf("event %s%s: start %w", ev.ID, tag, err)
	}
	end, err := parse(ev.End)
	if err != nil {
		return fmt.Errorf("event %s%s: end %w", ev.ID, tag, err)
	}
	if !end.after(start) {
		return fmt.Errorf("event %s%s: end %s %s %s", ev.ID, tag, ev.End, endMsg, ev.Start)
	}
	if ev.RRule != nil {
		if err := validateRRule(*ev.RRule, start); err != nil {
			return fmt.Errorf("event %s: %w", ev.ID, err)
		}
	}
	return nil
}

func normalizeDoc(raw []byte) (Doc, error) {
	var d Doc
	if err := decodeStrict(raw, &d); err != nil {
		return Doc{}, err
	}
	if d.SchemaVersion != SchemaVersion {
		return Doc{}, fmt.Errorf("schemaVersion %q is not %q", d.SchemaVersion, SchemaVersion)
	}
	if d.View.Mode == "" {
		d.View.Mode = "week"
	}
	switch d.View.Mode {
	case "month", "week", "day":
	default:
		return Doc{}, fmt.Errorf("view mode %q is not one of month|week|day", d.View.Mode)
	}
	if d.View.Date == "" {
		d.View.Date = "2026-03-09"
	}
	if _, err := parseWallDate(d.View.Date); err != nil {
		return Doc{}, fmt.Errorf("view date: %w", err)
	}
	return d, nil
}

var weekdayCode = [...]string{"SU", "MO", "TU", "WE", "TH", "FR", "SA"}

func weekdayFromCode(code string) (time.Weekday, bool) {
	u := strings.ToUpper(code)
	for i, c := range weekdayCode {
		if c == u {
			return time.Weekday(i), true
		}
	}
	return 0, false
}
