package netx

import (
	"encoding/json"
	"math"
	"sort"
	"time"
)

// Sample is one probe result.
type Sample struct {
	Seq  int       `json:"seq"`
	Time time.Time `json:"time"`
	OK   bool      `json:"ok"`
	RTT  float64   `json:"rttMs,omitempty"` // wall-clock ms; valid when OK
}

// Stats summarises a probe series. All times are milliseconds.
//
// Jitter definitions (docs/research/network.md §3.2):
//   - Jitter: mean absolute difference between consecutive received RTTs
//     (the definition Cloudflare's speed test uses).
//   - JitterRFC3550: RFC 3550 §6.4.1-style smoothed estimator applied to RTT
//     deltas, J += (|D| - J) / 16, reported after the last sample.
//
// Percentiles use linear interpolation between closest ranks.
type Stats struct {
	Sent          int     `json:"sent"`
	Received      int     `json:"received"`
	LossPct       float64 `json:"lossPct"`
	Min           float64 `json:"minMs"`
	Avg           float64 `json:"avgMs"`
	Max           float64 `json:"maxMs"`
	P50           float64 `json:"p50Ms"`
	P95           float64 `json:"p95Ms"`
	StdDev        float64 `json:"stddevMs"`
	Jitter        float64 `json:"jitterMs"`
	JitterRFC3550 float64 `json:"jitterRfc3550Ms"`
}

// Valid reports whether at least one reply was received.
func (s Stats) Valid() bool { return s.Received > 0 }

// ComputeStats calculates Stats over samples in sequence order.
func ComputeStats(samples []Sample) Stats {
	s := Stats{Sent: len(samples)}
	var rtts []float64
	prev, havePrev := 0.0, false
	var sumDiff float64
	var nDiff int
	for _, x := range samples {
		if !x.OK {
			continue
		}
		rtts = append(rtts, x.RTT)
		if havePrev {
			d := math.Abs(x.RTT - prev)
			sumDiff += d
			nDiff++
			s.JitterRFC3550 += (d - s.JitterRFC3550) / 16
		}
		prev, havePrev = x.RTT, true
	}
	s.Received = len(rtts)
	if s.Sent > 0 {
		s.LossPct = 100 * float64(s.Sent-s.Received) / float64(s.Sent)
	}
	if len(rtts) == 0 {
		nan := math.NaN()
		s.Min, s.Avg, s.Max, s.P50, s.P95, s.StdDev, s.Jitter, s.JitterRFC3550 = nan, nan, nan, nan, nan, nan, nan, nan
		return s
	}
	if nDiff > 0 {
		s.Jitter = sumDiff / float64(nDiff)
	}
	sorted := append([]float64(nil), rtts...)
	sort.Float64s(sorted)
	s.Min, s.Max = sorted[0], sorted[len(sorted)-1]
	var sum float64
	for _, v := range rtts {
		sum += v
	}
	s.Avg = sum / float64(len(rtts))
	var ss float64
	for _, v := range rtts {
		ss += (v - s.Avg) * (v - s.Avg)
	}
	s.StdDev = math.Sqrt(ss / float64(len(rtts)))
	s.P50 = Percentile(sorted, 50)
	s.P95 = Percentile(sorted, 95)
	return s
}

// Percentile returns the p-th percentile (0..100) of an ascending slice
// using linear interpolation; NaN for an empty slice.
func Percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return math.NaN()
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	rank := p / 100 * float64(len(sorted)-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if hi >= len(sorted) {
		return sorted[len(sorted)-1]
	}
	f := rank - float64(lo)
	return sorted[lo] + (sorted[hi]-sorted[lo])*f
}

// mean of the received RTTs (NaN when none).
func meanRTT(samples []Sample) float64 {
	var sum float64
	n := 0
	for _, s := range samples {
		if s.OK {
			sum += s.RTT
			n++
		}
	}
	if n == 0 {
		return math.NaN()
	}
	return sum / float64(n)
}

// MarshalJSON writes NaN fields (no replies) as 0; check "received".
// encoding/json would otherwise fail on NaN.
func (s Stats) MarshalJSON() ([]byte, error) {
	type plain Stats
	return json.Marshal(plain(s.jsonSafe()))
}

// jsonSafe replaces NaN/Inf with 0.
func (s Stats) jsonSafe() Stats {
	for _, p := range []*float64{&s.Min, &s.Avg, &s.Max, &s.P50, &s.P95, &s.StdDev, &s.Jitter, &s.JitterRFC3550} {
		if math.IsNaN(*p) || math.IsInf(*p, 0) {
			*p = 0
		}
	}
	return s
}
