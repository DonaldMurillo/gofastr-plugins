package main

import (
	"context"

	"github.com/DonaldMurillo/gofastr-plugins/calendar"
)

func demoCalendarEvents(context.Context) ([]calendar.Event, error) {
	const ny = "America/New_York"
	return []calendar.Event{
		{ID: "gapend", Title: "Red-eye arrival", Start: "2026-03-08T01:30", End: "2026-03-08T02:00", Zone: ny},
		{ID: "standup", Title: "Standup", Start: "2026-02-02T09:00", End: "2026-02-02T09:30", Zone: ny,
			RRule: &calendar.RRule{Freq: "WEEKLY", ByDay: []string{"MO", "TU", "WE", "TH", "FR"}, Until: "2026-12-31"}},
		{ID: "board", Title: "Board review", Start: "2026-03-11T13:00", End: "2026-03-11T15:00", Zone: ny},
		{ID: "one2one", Title: "1:1 with Dana", Start: "2026-03-11T14:30", End: "2026-03-11T15:30", Zone: ny},
		{ID: "retro", Title: "Release retro", Start: "2026-01-13T10:00", End: "2026-01-13T11:00", Zone: ny,
			RRule: &calendar.RRule{Freq: "MONTHLY", ByDay: []string{"2TU"}}},
		{ID: "offsite", Title: "GoFastr offsite", Start: "2026-03-12", End: "2026-03-14", AllDay: true, Zone: ny},
		{ID: "deploy", Title: "Night deploy window", Start: "2026-03-07T23:30", End: "2026-03-08T00:30", Zone: ny},
		{ID: "fold", Title: "Fold-hour coffee", Start: "2026-11-01T01:30", End: "2026-11-01T02:30", Zone: ny},
	}, nil
}

func demoCalendarDoc() calendar.Doc {
	return calendar.Doc{SchemaVersion: calendar.SchemaVersion, View: calendar.View{Date: "2026-03-08", Mode: "week"}}
}
