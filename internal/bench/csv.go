package bench

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/Zazzop/cs2opt/internal/core"
)

// Column candidates per logical field. PresentMon 2.6.1 names depend on the
// mode (verified in CsvOutput.cpp): default -> MsBetweenPresents/MsGPUBusy,
// --v2_metrics -> FrameTime/GPUBusy, --v1_metrics -> msBetweenPresents/msGPUActive.
var columns = map[string][]string{
	"app":     {"Application"},
	"swap":    {"SwapChainAddress"},
	"ft":      {"MsBetweenPresents", "msBetweenPresents", "FrameTime", "MsBetweenAppStart"},
	"cpu":     {"MsCPUBusy", "CPUBusy"},
	"gpu":     {"MsGPUBusy", "GPUBusy", "msGPUActive"},
	"display": {"MsBetweenDisplayChange", "msBetweenDisplayChange", "DisplayedTime"},
	"input":   {"MsAllInputToPhotonLatency", "AllInputToPhotonLatency"},
	"click":   {"MsClickToPhotonLatency", "ClickToPhotonLatency"},
	"mode":    {"PresentMode"},
}

// Capture is a parsed PresentMon CSV.
type Capture struct {
	Application string            `json:"application"`
	SwapChain   string            `json:"swapChain"`
	Columns     map[string]string `json:"columns"` // logical -> header used
	Frames      []Frame           `json:"-"`
	OtherApps   []string          `json:"otherApps,omitempty"`
	Encoding    string            `json:"encoding"`
}

// DecodeCSVBytes strips a UTF-8 BOM or converts UTF-16LE (BOM FF FE).
func DecodeCSVBytes(b []byte) ([]byte, string) {
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return b[3:], "utf-8-bom"
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		return core.DecodeConsole(b), "utf-16le"
	}
	return b, "utf-8"
}

// ParseCSV parses PresentMon output. If process is non-empty only that
// Application is used; otherwise the application with the most frames.
// Within the application the swap chain with the most frames is used.
func ParseCSV(r io.Reader, process string) (*Capture, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	data, enc := DecodeCSVBytes(raw)
	cr := csv.NewReader(bytes.NewReader(data))
	cr.FieldsPerRecord = -1
	cr.ReuseRecord = false
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("PresentMon CSV has no header: %w", err)
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.TrimSpace(h)] = i
	}
	cap := &Capture{Columns: map[string]string{}, Encoding: enc}
	col := map[string]int{}
	for logical, cands := range columns {
		for _, cname := range cands {
			if i, ok := idx[cname]; ok {
				col[logical], cap.Columns[logical] = i, cname
				break
			}
		}
	}
	if _, ok := col["ft"]; !ok {
		return nil, errors.New("not a PresentMon CSV: no MsBetweenPresents / FrameTime / msBetweenPresents column")
	}
	type key struct{ app, swap string }
	groups := map[key][]Frame{}
	appCount := map[string]int{}
	field := func(rec []string, logical string) string {
		if i, ok := col[logical]; ok && i < len(rec) {
			return strings.TrimSpace(rec[i])
		}
		return ""
	}
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			continue // skip a malformed row (e.g. truncated last line)
		}
		app := field(rec, "app")
		ft := parseNum(field(rec, "ft"))
		if math.IsNaN(ft) || ft <= 0 {
			continue
		}
		f := Frame{FrameTimeMs: ft, CPUBusyMs: parseNum(field(rec, "cpu")), GPUBusyMs: parseNum(field(rec, "gpu")),
			DisplayMs: parseNum(field(rec, "display")), ClickToPhoton: parseNum(field(rec, "click")),
			InputMs: parseNum(field(rec, "input")), PresentMode: field(rec, "mode")}
		k := key{app, field(rec, "swap")}
		groups[k] = append(groups[k], f)
		appCount[app]++
	}
	if len(groups) == 0 {
		return nil, errors.New("PresentMon CSV contains no frames")
	}
	bestApp := ""
	if process != "" {
		for a := range appCount {
			if strings.EqualFold(a, process) {
				bestApp = a
			}
		}
		if bestApp == "" {
			return nil, fmt.Errorf("no frames for %s in the capture (apps seen: %s)", process, strings.Join(keys(appCount), ", "))
		}
	} else {
		for a, n := range appCount {
			if bestApp == "" || n > appCount[bestApp] || (n == appCount[bestApp] && a < bestApp) {
				bestApp = a
			}
		}
	}
	var best key
	for k, fr := range groups {
		if k.app == bestApp && (best.app == "" || len(fr) > len(groups[best]) || (len(fr) == len(groups[best]) && k.swap < best.swap)) {
			best = k
		}
	}
	cap.Application, cap.SwapChain, cap.Frames = best.app, best.swap, groups[best]
	for a := range appCount {
		if a != bestApp {
			cap.OtherApps = append(cap.OtherApps, a)
		}
	}
	return cap, nil
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func parseNum(s string) float64 {
	if s == "" || strings.EqualFold(s, "NA") {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

func strconvF(f float64, prec int) string { return strconv.FormatFloat(f, 'f', prec, 64) }
