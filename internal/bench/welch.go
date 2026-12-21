package bench

import "math"

// tTwoSided95 and tOneSided80 are Student's t quantiles (0.975 and 0.80) for
// 1..30 degrees of freedom. Welch rounds the degrees of freedom down and stops
// at 30: both make the interval slightly too wide, never too narrow.
var (
	tTwoSided95 = [30]float64{12.706, 4.303, 3.182, 2.776, 2.571, 2.447, 2.365, 2.306, 2.262, 2.228,
		2.201, 2.179, 2.160, 2.145, 2.131, 2.120, 2.110, 2.101, 2.093, 2.086,
		2.080, 2.074, 2.069, 2.064, 2.060, 2.056, 2.052, 2.048, 2.045, 2.042}
	tOneSided80 = [30]float64{1.376, 1.061, 0.978, 0.941, 0.920, 0.906, 0.896, 0.889, 0.883, 0.879,
		0.876, 0.873, 0.870, 0.868, 0.866, 0.865, 0.863, 0.862, 0.861, 0.860,
		0.859, 0.858, 0.858, 0.857, 0.856, 0.856, 0.855, 0.855, 0.854, 0.854}
)

// Interval is the change from A to B in percent with its 95 % range.
type Interval struct {
	DeltaPct float64
	LowPct   float64
	HighPct  float64
	// MinDetectablePct is the change that runs with this spread would show
	// about 80 % of the time. Anything smaller can easily stay hidden.
	MinDetectablePct float64
}

// Welch compares two sets of runs with Welch's t interval on ln(value). One
// run is one sample: the thousands of frames inside a run share the same boot,
// route and moment, so they say nothing about how much runs differ. ok is
// false with fewer than two runs on a side or a value that is not positive.
func Welch(a, b []float64) (iv Interval, ok bool) {
	ma, va, okA := logMeanVar(a)
	mb, vb, okB := logMeanVar(b)
	if !okA || !okB {
		return Interval{}, false
	}
	na, nb := float64(len(a)), float64(len(b))
	va, vb = va/na, vb/nb
	v := va + vb
	i := len(tTwoSided95) - 1
	if v > 0 {
		df := v * v / (va*va/(na-1) + vb*vb/(nb-1))
		i = max(0, min(i, int(df)-1))
	}
	se := math.Sqrt(v)
	d, h := mb-ma, tTwoSided95[i]*se
	pct := func(x float64) float64 { return 100 * math.Expm1(x) }
	return Interval{DeltaPct: pct(d), LowPct: pct(d - h), HighPct: pct(d + h),
		MinDetectablePct: pct((tTwoSided95[i] + tOneSided80[i]) * se)}, true
}

// logMeanVar returns mean and sample variance of ln(v).
func logMeanVar(v []float64) (mean, variance float64, ok bool) {
	if len(v) < 2 {
		return 0, 0, false
	}
	l := make([]float64, len(v))
	for i, x := range v {
		if !(x > 0) || math.IsInf(x, 0) {
			return 0, 0, false
		}
		l[i] = math.Log(x)
		mean += l[i]
	}
	mean /= float64(len(l))
	for _, x := range l {
		variance += (x - mean) * (x - mean)
	}
	return mean, variance / float64(len(l)-1), true
}

// geoMean is the typical value of a side: Welch works on logarithms, so the
// change it reports is the ratio of the two geometric means.
func geoMean(v []float64) float64 {
	s := 0.0
	for _, x := range v {
		if !(x > 0) {
			return average(v)
		}
		s += math.Log(x)
	}
	return math.Exp(s / float64(len(v)))
}

func average(v []float64) float64 { return sum(v) / float64(len(v)) }
