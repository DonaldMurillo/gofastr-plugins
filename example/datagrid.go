package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/datagrid"
)

const (
	demoGridRows           = 100_000
	demoGridMaxExports     = 8
	demoGridMaxExportBytes = 32 << 20
)

var (
	demoGridFirst     = []string{"Alice", "Bruno", "Carmen", "Dara", "Eli", "Farah", "Gustav", "Hana", "Ivan", "Jia", "Kofi", "Lena", "Milo", "Nadia", "Omar", "Priya"}
	demoGridLast      = []string{"Alvarez", "Bishop", "Chen", "Duarte", "Eriksen", "Fontaine", "Gruber", "Haddad", "Iversen", "Jimenez", "Kowalski", "Lindqvist", "Moreau", "Nakamura", "Okafor", "Petrov"}
	demoGridCompanies = []string{
		"Northwind", "Initech", "Acme Corp", "Globex", "Umbrella", "Stark Industries", "Wayne Enterprises", "Soylent",
		"Hooli", "Pied Piper", "Duffin", "Vandelay", "Sterling Cooper", "Massive Dynamic", "Tyrell", "Cyberdyne",
		"Oceanic", "Wonka", "Gekko", "Nakatomi", "Dolores", "Aperture", "Abstergo", "Veidt",
		"Dunder", "Paper", "Prestige", "Greedo", "Luthor", "Gringotts", "Flowers", "Blue Sun",
	}
	demoGridCities = []string{
		"Lisbon", "Osaka", "Krakow", "Bogota", "Hanoi", "Cairo", "Tallinn", "Perth",
		"Toronto", "Nairobi", "Oslo", "Quito", "Riga", "Seville", "Taipei", "Valpo",
		"Windhoek", "Yerevan", "Zagreb", "Bergen", "Cusco", "Dakar", "Essaouira", "Faro",
	}
	demoGridStatuses = []string{"active", "pending", "blocked", "expired"}
	demoGridDataset  = &demoDataset{}
)

func demoGridDoc() datagrid.Doc {
	return datagrid.Doc{
		SchemaVersion: datagrid.SchemaVersion,
		Columns: []datagrid.Column{
			{Field: "id", Header: "ID", Width: 128, Sortable: true},
			{Field: "name", Header: "Name", Width: 160, Sortable: true, Editable: true},
			{Field: "email", Header: "Email", Width: 210},
			{Field: "company", Header: "Company", Width: 150, Sortable: true},
			{Field: "city", Header: "City", Width: 112, Sortable: true},
			{Field: "amount", Header: "Amount", Width: 96, Type: "number", Sortable: true},
			{Field: "status", Header: "Status", Width: 104, Editable: true},
		},
		PageSize: 100,
	}
}

type demoDataset struct {
	mu    sync.RWMutex
	edits map[string]map[string]string
}

func (d *demoDataset) row(n int) datagrid.Row {
	t := (n * 7919) % 9973
	id := fmt.Sprintf("ROW-%06d", n)
	cells := map[string]string{
		"id": id, "name": demoGridFirst[n%16] + " " + demoGridLast[(n/16)%16],
		"email": fmt.Sprintf("user%d@example.com", n), "company": demoGridCompanies[n%32],
		"city": demoGridCities[n%24], "amount": fmt.Sprintf("%d.%d", t/10, t%10), "status": demoGridStatuses[n%4],
	}
	d.mu.RLock()
	for k, v := range d.edits[id] {
		cells[k] = v
	}
	d.mu.RUnlock()
	return datagrid.Row{ID: id, Cells: cells}
}

func (d *demoDataset) rows(_ context.Context, q datagrid.RowsQuery) (datagrid.RowsPage, error) {
	numeric := map[string]bool{}
	for _, c := range q.Columns {
		if c.Type == "number" {
			numeric[c.Field] = true
		}
	}
	filter := strings.ToLower(q.Filter)
	idx := make([]int, 0, demoGridRows)
	for n := range demoGridRows {
		if filter != "" {
			hit := false
			for _, v := range d.row(n).Cells {
				if strings.Contains(strings.ToLower(v), filter) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		idx = append(idx, n)
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ra, rb := d.row(idx[a]), d.row(idx[b])
		for _, s := range q.Sort {
			va, vb := ra.Cells[s.Field], rb.Cells[s.Field]
			var c int
			if numeric[s.Field] {
				fa, _ := strconv.ParseFloat(va, 64)
				fb, _ := strconv.ParseFloat(vb, 64)
				c = cmp.Compare(fa, fb)
			} else {
				c = strings.Compare(va, vb)
			}
			if s.Dir == "desc" {
				c = -c
			}
			if c != 0 {
				return c < 0
			}
		}
		return false
	})
	lastRow := len(idx)
	if q.StartRow >= lastRow {
		return datagrid.RowsPage{Rows: []datagrid.Row{}, LastRow: lastRow}, nil
	}
	end := min(q.EndRow, lastRow)
	page := make([]datagrid.Row, 0, end-q.StartRow)
	for _, n := range idx[q.StartRow:end] {
		page = append(page, d.row(n))
	}
	return datagrid.RowsPage{Rows: page, LastRow: lastRow}, nil
}

func (d *demoDataset) writeCell(_ context.Context, req datagrid.CellWriteRequest) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.edits == nil {
		d.edits = map[string]map[string]string{}
	}
	if d.edits[req.RowID] == nil {
		d.edits[req.RowID] = map[string]string{}
	}
	d.edits[req.RowID][req.Field] = req.Value
	return nil
}

var demoGridExports struct {
	mu    sync.Mutex
	byID  map[string][]byte
	order []string
}

func demoGridExport(_ context.Context, req datagrid.ExportRequest) (string, error) {
	b, err := io.ReadAll(io.LimitReader(req.CSV, demoGridMaxExportBytes+1))
	if err != nil {
		return "", fmt.Errorf("demo export: reading CSV stream: %w", err)
	}
	if len(b) > demoGridMaxExportBytes {
		return "", fmt.Errorf("demo export: %d bytes exceeds the %d-byte demo store cap", len(b), demoGridMaxExportBytes)
	}
	id := shortHash(b)
	demoGridExports.mu.Lock()
	defer demoGridExports.mu.Unlock()
	if demoGridExports.byID == nil {
		demoGridExports.byID = map[string][]byte{}
	}
	if _, exists := demoGridExports.byID[id]; !exists {
		if len(demoGridExports.order) >= demoGridMaxExports {
			delete(demoGridExports.byID, demoGridExports.order[0])
			demoGridExports.order = demoGridExports.order[1:]
		}
		demoGridExports.order = append(demoGridExports.order, id)
		demoGridExports.byID[id] = b
	}
	return "/datagrid/exported/" + id, nil
}

func registerDemoGridExportRoute(rt interface{ Get(string, http.Handler) }) {
	rt.Get("/datagrid/exported/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		demoGridExports.mu.Lock()
		b, ok := demoGridExports.byID[r.PathValue("id")]
		demoGridExports.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", `attachment; filename="datagrid-export.csv"`)
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
	}))
}
