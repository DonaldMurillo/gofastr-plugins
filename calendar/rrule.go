package calendar

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const maxCount = 100_000

type byDayRule struct {
	weekday time.Weekday
	ordinal int
}

func parseByDay(s string) (byDayRule, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return byDayRule{}, fmt.Errorf("empty BYDAY element")
	}
	ordinal, code := 0, s
	if len(s) > 2 {
		n, err := strconv.Atoi(s[:len(s)-2])
		if err != nil || n == 0 {
			return byDayRule{}, fmt.Errorf("BYDAY %q is not a weekday code or an nth-weekday like 2TU/-1FR", s)
		}
		if n > 5 || n < -1 {
			return byDayRule{}, fmt.Errorf("BYDAY %q ordinal out of range (want -1..5)", s)
		}
		ordinal, code = n, s[len(s)-2:]
	}
	wd, ok := weekdayFromCode(code)
	if !ok {
		return byDayRule{}, fmt.Errorf("BYDAY %q is not a weekday code (MO..SU)", s)
	}
	return byDayRule{weekday: wd, ordinal: ordinal}, nil
}

func validateRRule(r RRule, start wall) error {
	freq := strings.ToUpper(r.Freq)
	switch freq {
	case "DAILY", "WEEKLY", "MONTHLY":
	default:
		return fmt.Errorf("rrule freq %q is not in the supported set DAILY|WEEKLY|MONTHLY (everything else is rejected, not approximated)", r.Freq)
	}
	if r.Interval < 0 {
		return fmt.Errorf("rrule interval %d is negative", r.Interval)
	}
	if r.Count < 0 {
		return fmt.Errorf("rrule count %d is negative", r.Count)
	}
	if r.Count > maxCount {
		return fmt.Errorf("rrule count %d exceeds cap %d", r.Count, maxCount)
	}
	if r.Count > 0 && r.Until != "" {
		return fmt.Errorf("rrule carries both COUNT=%d and UNTIL=%q — RFC 5545 forbids the pair; pick one", r.Count, r.Until)
	}
	if r.Until != "" {
		u, err := parseWallDate(r.Until)
		if err != nil {
			return fmt.Errorf("rrule until: %w", err)
		}
		if u.before(start.atMidnight()) {
			return fmt.Errorf("rrule until %s is before the event start %s", r.Until, start.dateStr())
		}
	}
	if len(r.ByDay) > maxByDayRules {
		return fmt.Errorf("rrule has %d BYDAY rules (max %d)", len(r.ByDay), maxByDayRules)
	}
	for _, s := range r.ByDay {
		rule, err := parseByDay(s)
		if err != nil {
			return err
		}
		if rule.ordinal != 0 && freq != "MONTHLY" {
			return fmt.Errorf("BYDAY %q carries an ordinal, which is only valid with MONTHLY", s)
		}
	}
	return nil
}

func enumSeries(ev Event, horizon wall, visit func(wall) bool) (int, error) {
	start, err := parseWallAuto(ev.Start)
	if err != nil {
		return 0, err
	}
	rule := *ev.RRule
	interval := max(1, rule.Interval)
	rules := make([]byDayRule, 0, len(rule.ByDay))
	allowed := map[time.Weekday]bool{}
	for _, s := range rule.ByDay {
		b, err := parseByDay(s)
		if err != nil {
			return 0, err
		}
		rules = append(rules, b)
		allowed[b.weekday] = true
	}

	var until wall
	haveUntil := rule.Until != ""
	if haveUntil {
		u, _ := parseWallDate(rule.Until)
		until = u.endOfDay()
	}
	emitted, stopped := 0, false
	emit := func(c wall) bool {
		if (rule.Count > 0 && emitted >= rule.Count) || (haveUntil && c.after(until)) {
			return false
		}
		emitted++
		return visit(c)
	}

	switch strings.ToUpper(rule.Freq) {
	case "DAILY":
		for c := start; !stopped && !c.after(horizon); c = c.addDays(interval) {
			if len(allowed) > 0 && !allowed[c.weekday()] {
				continue
			}
			stopped = !emit(c)
		}
	case "WEEKLY":
		if len(allowed) == 0 {
			allowed[start.weekday()] = true
		}
		weekStart := start.addDays(-((int(start.weekday()) + 6) % 7))
		for ; !stopped && !weekStart.after(horizon); weekStart = weekStart.addDays(7 * interval) {
			for i := 0; i < 7 && !stopped; i++ {
				c := weekStart.addDays(i)
				if c.after(horizon) {
					stopped = true
				} else if !c.before(start) && allowed[c.weekday()] {
					stopped = !emit(c)
				}
			}
		}
	case "MONTHLY":
		for year, month := start.year, start.month; !stopped; year, month = stepMonth(year, month, interval) {
			if (wall{year: year, month: month, day: 1, hour: start.hour, min: start.min}).after(horizon) {
				break
			}
			var candidates []wall
			if len(rules) == 0 {
				if start.day <= daysInMonth(year, month) {
					candidates = []wall{{year: year, month: month, day: start.day, hour: start.hour, min: start.min}}
				}
			} else {
				for _, b := range rules {
					candidates = append(candidates, nthWeekdayOfMonth(year, month, b, start.hour, start.min)...)
				}
				sort.Slice(candidates, func(i, j int) bool { return candidates[i].before(candidates[j]) })
			}
			for _, c := range candidates {
				if c.after(horizon) {
					stopped = true
					break
				}
				if !c.before(start) && !emit(c) {
					stopped = true
					break
				}
			}
		}
	}
	return emitted, nil
}

func stepMonth(year int, month time.Month, n int) (int, time.Month) {
	m := int(month) - 1 + n
	return year + m/12, time.Month(m%12 + 1)
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func nthWeekdayOfMonth(year int, month time.Month, b byDayRule, hour, min int) []wall {
	dim := daysInMonth(year, month)
	var matching []wall
	for d := 1; d <= dim; d++ {
		if time.Date(year, month, d, 0, 0, 0, 0, time.UTC).Weekday() == b.weekday {
			matching = append(matching, wall{year: year, month: month, day: d, hour: hour, min: min})
		}
	}
	switch {
	case b.ordinal == 0:
		return matching
	case b.ordinal > 0 && b.ordinal <= len(matching):
		return matching[b.ordinal-1 : b.ordinal]
	case b.ordinal < 0 && len(matching) > 0:
		return matching[len(matching)-1:]
	default:
		return nil
	}
}
