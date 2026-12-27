package eject

import (
	"bytes"
	"io/fs"
	"sort"

	"github.com/DonaldMurillo/gofastr-plugins/internal/registry"
)

type Drift int

const (
	DriftNone Drift = iota
	DriftLocal
	DriftUpstream
	DriftBoth
	DriftMissing
)

var driftNames = [...]string{
	DriftNone: "none", DriftLocal: "local-edit", DriftUpstream: "upstream-changed",
	DriftBoth: "both", DriftMissing: "missing",
}

func (d Drift) String() string {
	if int(d) >= 0 && int(d) < len(driftNames) {
		return driftNames[d]
	}
	return "?"
}

type DriftEntry struct {
	Rel   string
	Drift Drift
	Diff  string
}

func Compare(src fs.FS, p registry.Plugin, o Options, lock *Lock) ([]DriftEntry, error) {
	var lp *LockPlugin
	if lock != nil {
		lp = lock.Plugins[p.Name]
	}
	seen := map[string]bool{}
	var out []DriftEntry
	if _, err := walkPluginFiles(src, p, o, func(rel, _ string, upstream, content []byte) error {
		seen[rel] = true
		out = append(out, classifyDrift(o, rel, lpEntry(lp, rel), upstream, content))
		return nil
	}); err != nil {
		return nil, err
	}
	if lp != nil {
		var stale []string
		for rel := range lp.Files {
			if !seen[rel] {
				stale = append(stale, rel)
			}
		}
		sort.Strings(stale)
		for _, rel := range stale {
			out = append(out, DriftEntry{Rel: rel, Drift: DriftUpstream})
		}
	}
	return out, nil
}

func classifyDrift(o Options, rel string, entry *FileHashes, upstream, vendored []byte) DriftEntry {
	diskHash, onDisk := diskFileHash(o, rel)
	if !onDisk {
		return DriftEntry{Rel: rel, Drift: DriftMissing}
	}
	if entry == nil {
		return DriftEntry{Rel: rel, Drift: DriftLocal}
	}
	upstreamChanged := entry.Upstream != sha256hex(upstream)
	localChanged := entry.Vendored != diskHash
	switch {
	case upstreamChanged && localChanged:
		return DriftEntry{Rel: rel, Drift: DriftBoth, Diff: diffFor(rel, diskBytes(o, rel), vendored, "your copy", "upstream, re-ejected")}
	case upstreamChanged && !localChanged:
		if diskHash == sha256hex(vendored) {
			return DriftEntry{Rel: rel, Drift: DriftNone}
		}
		return DriftEntry{Rel: rel, Drift: DriftUpstream, Diff: diffFor(rel, diskBytes(o, rel), vendored, "your copy", "upstream, re-ejected")}
	case !upstreamChanged && localChanged:
		return DriftEntry{Rel: rel, Drift: DriftLocal, Diff: diffFor(rel, vendored, diskBytes(o, rel), "as ejected", "your copy")}
	default:
		return DriftEntry{Rel: rel, Drift: DriftNone}
	}
}

func diffFor(rel string, a, b []byte, labelA, labelB string) string {
	if !looksTextual(a) || !looksTextual(b) {
		return ""
	}
	return unifiedDiff(a, b, rel+" ("+labelA+")", rel+" ("+labelB+")")
}

func looksTextual(b []byte) bool {
	return !bytes.ContainsRune(b[:min(len(b), 512)], 0)
}

func diskBytes(o Options, rel string) []byte {
	b, _ := readDiskFile(o, rel)
	return b
}

func lpEntry(lp *LockPlugin, rel string) *FileHashes {
	if lp == nil {
		return nil
	}
	return lp.Files[rel]
}
