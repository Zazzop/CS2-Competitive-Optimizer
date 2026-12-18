package bench

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
)

// nanSafeJSON marshals a struct's top-level fields, writing NaN/Inf float64
// values as null ("not measured") instead of failing like encoding/json.
// Nested values use their own MarshalJSON.
func nanSafeJSON(v any) ([]byte, error) {
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	out := make(map[string]any, rt.NumField())
	var order []string
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		fv := rv.Field(i)
		if strings.Contains(opts, "omitempty") && fv.IsZero() {
			continue
		}
		var val any = fv.Interface()
		if fv.Kind() == reflect.Float64 {
			if x := fv.Float(); math.IsNaN(x) || math.IsInf(x, 0) {
				val = nil
			}
		}
		out[name] = val
		order = append(order, name)
	}
	// Keep declaration order for readable output.
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range order {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(out[k])
		if err != nil {
			return nil, err
		}
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

// MarshalJSON writes unavailable values as null.
func (m Metrics) MarshalJSON() ([]byte, error) { type a Metrics; return nanSafeJSON(a(m)) }

// MarshalJSON writes unavailable values as null.
func (h HalfMetrics) MarshalJSON() ([]byte, error) { type a HalfMetrics; return nanSafeJSON(a(h)) }

// MarshalJSON writes unavailable values as null.
func (p TelemetryPoint) MarshalJSON() ([]byte, error) {
	type a TelemetryPoint
	return nanSafeJSON(a(p))
}

// MarshalJSON writes unavailable values as null.
func (s TelemetrySummary) MarshalJSON() ([]byte, error) {
	type a TelemetrySummary
	return nanSafeJSON(a(s))
}
