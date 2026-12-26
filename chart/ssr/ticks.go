package ssr

import (
	"math"
	"slices"
	"strconv"
)

// Faithful port of d3-array 3.2.4 ticks/tickIncrement/tickStep so server SVG
// and Observable Plot agree bit-for-bit on tick values and labels.
var (
	e10 = math.Sqrt(50)
	e5  = math.Sqrt(10)
	e2  = math.Sqrt(2)
)

func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

func tickSpec(start, stop, count float64) (i1, i2, inc float64) {
	step := (stop - start) / math.Max(0, count)
	power := math.Floor(math.Log10(step))
	err := step / math.Pow(10, power)
	factor := 1.0
	switch {
	case err >= e10:
		factor = 10
	case err >= e5:
		factor = 5
	case err >= e2:
		factor = 2
	}
	if power < 0 {
		inc = math.Pow(10, -power) / factor
		i1, i2 = jsRound(start*inc), jsRound(stop*inc)
		if i1/inc < start {
			i1++
		}
		if i2/inc > stop {
			i2--
		}
		inc = -inc
	} else {
		inc = math.Pow(10, power) * factor
		i1, i2 = jsRound(start/inc), jsRound(stop/inc)
		if i1*inc < start {
			i1++
		}
		if i2*inc > stop {
			i2--
		}
	}
	if i2 < i1 && 0.5 <= count && count < 2 {
		return tickSpec(start, stop, count*2)
	}
	return i1, i2, inc
}

func Ticks(start, stop, count float64) []float64 {
	if !(count > 0) || math.IsNaN(start) || math.IsNaN(stop) || math.IsInf(start, 0) || math.IsInf(stop, 0) {
		return nil
	}
	if start == stop {
		return []float64{start}
	}
	reverse := stop < start
	lo, hi := start, stop
	if reverse {
		lo, hi = stop, start
	}
	i1, i2, inc := tickSpec(lo, hi, count)
	if !(i2 >= i1) {
		return nil
	}
	n := int(i2 - i1 + 1)
	out := make([]float64, n)
	if inc < 0 {
		for i := range n {
			out[i] = (i1 + float64(i)) / -inc
		}
	} else {
		for i := range n {
			out[i] = (i1 + float64(i)) * inc
		}
	}
	if reverse {
		slices.Reverse(out)
	}
	return out
}

func TickIncrement(start, stop, count float64) float64 {
	_, _, inc := tickSpec(start, stop, count)
	return inc
}

func TickStep(start, stop, count float64) float64 {
	reverse := stop < start
	lo, hi, sign := start, stop, 1.0
	if reverse {
		lo, hi, sign = stop, start, -1
	}
	inc := TickIncrement(lo, hi, count)
	if inc < 0 {
		return sign * (1 / -inc)
	}
	return sign * inc
}

func tickStepLabelPrecision(step float64) int {
	if !(step > 0) || math.IsInf(step, 0) || math.IsNaN(step) {
		return 0
	}
	for p := 0; p <= 17; p++ {
		if s := strconv.FormatFloat(step, 'f', p, 64); mustParseFloat(s) == step {
			return p
		}
	}
	return 17
}

func mustParseFloat(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN()
	}
	return v
}

func FormatFloatFixed(v float64, p int) string {
	if v == 0 {
		v = 0
	}
	return strconv.FormatFloat(v, 'f', p, 64)
}

func TickLabels(domain [2]float64, count int) []string {
	c := float64(count)
	ts := Ticks(domain[0], domain[1], c)
	if ts == nil {
		return nil
	}
	p := tickStepLabelPrecision(TickStep(domain[0], domain[1], c))
	out := make([]string, len(ts))
	for i, v := range ts {
		out[i] = FormatFloatFixed(v, p)
	}
	return out
}
