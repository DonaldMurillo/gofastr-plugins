package eject

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
)

func unifiedDiff(a, b []byte, labelA, labelB string) string {
	ops := diffOps(splitLines(a), splitLines(b))
	if !slices.ContainsFunc(ops, func(o op) bool { return o.kind != '=' }) {
		return ""
	}
	var out strings.Builder
	if labelA != "" || labelB != "" {
		fmt.Fprintf(&out, "--- %s\n+++ %s\n", labelA, labelB)
	}
	for _, h := range groupHunks(ops, 3) {
		fmt.Fprintf(&out, "@@ -%s +%s @@\n%s", h.aRange, h.bRange, h.body)
	}
	return out.String()
}

type op struct {
	kind byte
	line string
}

func diffOps(la, lb []string) []op {
	n, m := len(la), len(lb)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if la[i] == lb[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	var out []op
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case la[i] == lb[j]:
			out = append(out, op{'=', la[i]})
			i, j = i+1, j+1
		case dp[i+1][j] >= dp[i][j+1]:
			out = append(out, op{'-', la[i]})
			i++
		default:
			out = append(out, op{'+', lb[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, op{'-', la[i]})
	}
	for ; j < m; j++ {
		out = append(out, op{'+', lb[j]})
	}
	return out
}

type hunk struct{ aRange, bRange, body string }

func groupHunks(ops []op, ctx int) []hunk {
	var hunks []hunk
	changeStart := -1
	for i := range ops {
		if ops[i].kind != '=' {
			if changeStart == -1 {
				start := i
				for k := 0; k < ctx && start > 0 && ops[start-1].kind == '='; k++ {
					start--
				}
				changeStart = start
			}
		} else if changeStart != -1 {
			merged := false
			for k := 1; k <= 2*ctx && i+k < len(ops); k++ {
				if ops[i+k].kind != '=' {
					merged = true
					break
				}
			}
			if !merged {
				end := i
				for k := 0; k < ctx && end < len(ops) && ops[end].kind == '='; k++ {
					end++
				}
				hunks = append(hunks, formatHunk(ops, changeStart, end))
				changeStart = -1
			}
		}
	}
	if changeStart != -1 {
		hunks = append(hunks, formatHunk(ops, changeStart, len(ops)))
	}
	return hunks
}

func formatHunk(ops []op, start, end int) hunk {
	aLine, bLine := 1, 1
	for _, o := range ops[:start] {
		if o.kind != '+' {
			aLine++
		}
		if o.kind != '-' {
			bLine++
		}
	}
	var body strings.Builder
	aCount, bCount := 0, 0
	for _, o := range ops[start:end] {
		prefix := " "
		if o.kind != '=' {
			prefix = string(o.kind)
		}
		body.WriteString(prefix + o.line)
		if o.kind != '+' {
			aCount++
		}
		if o.kind != '-' {
			bCount++
		}
	}
	return hunk{rangeStr(aLine, aCount), rangeStr(bLine, bCount), body.String()}
}

func rangeStr(start, count int) string {
	switch count {
	case 0:
		return fmt.Sprintf("%d,0", start-1)
	case 1:
		return fmt.Sprintf("%d", start)
	default:
		return fmt.Sprintf("%d,%d", start, count)
	}
}

func splitLines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	lines := bytes.Split(b, []byte("\n"))
	if len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	out := make([]string, len(lines))
	for i, ln := range lines {
		out[i] = string(ln) + "\n"
	}
	return out
}
