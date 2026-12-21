package bench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Summary is the stored result of one benchmark session.
type Summary struct {
	ID         string            `json:"id"`
	Label      string            `json:"label,omitempty"`
	Note       string            `json:"note,omitempty"`
	Group      string            `json:"group,omitempty"` // runs of one 'benchmark run --runs N'
	Run        int               `json:"run,omitempty"`
	Source     string            `json:"source"` // presentmon-timed | presentmon-manual | import
	Process    string            `json:"process"`
	Started    time.Time         `json:"started"`
	Requested  int               `json:"requestedSeconds,omitempty"`
	PresentMon string            `json:"presentMon,omitempty"`
	Columns    map[string]string `json:"columns,omitempty"`
	Encoding   string            `json:"csvEncoding,omitempty"`
	SwapChain  string            `json:"swapChain,omitempty"`
	OtherApps  []string          `json:"otherApps,omitempty"`
	Metrics    Metrics           `json:"metrics"`
	Telemetry  *TelemetrySummary `json:"telemetry,omitempty"`
	Env        *Env              `json:"env,omitempty"` // absent in imports and in files of version 1.0.0
	Notes      []string          `json:"notes,omitempty"`
}

// ActiveSession is the state of a manual (start/stop) capture.
type ActiveSession struct {
	ID      string    `json:"id"`
	PID     int       `json:"pid"`
	Process string    `json:"process"`
	Label   string    `json:"label,omitempty"`
	Note    string    `json:"note,omitempty"`
	Started time.Time `json:"started"`
	CSV     string    `json:"csv"`
	Exe     string    `json:"exe"`
}

func benchRoot(c *cli.Ctx) string { return filepath.Join(c.Paths.Data, "benchmarks") }

var idRe = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}(-[a-z0-9-]{1,40})?(-r[0-9]{1,2})?$`)

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func newID(label string, now time.Time) string {
	id := now.Format("20060102-150405")
	if s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(label), "-"), "-"); s != "" {
		if len(s) > 40 {
			s = strings.Trim(s[:40], "-")
		}
		id += "-" + s
	}
	return id
}

// freshID is newID, moved on by a second at a time while that id is taken, so
// two captures or imports in the same second never overwrite each other.
func freshID(c *cli.Ctx, label string, now time.Time) string {
	for {
		id := newID(label, now)
		if _, err := os.Stat(filepath.Join(benchRoot(c), id)); err != nil {
			return id
		}
		now = now.Add(time.Second)
	}
}

func sessionDir(c *cli.Ctx, id string) (string, error) {
	if !idRe.MatchString(id) {
		return "", fmt.Errorf("%w: invalid benchmark id %q", cli.ErrUsage, id)
	}
	return filepath.Join(benchRoot(c), id), nil
}

func saveSummary(c *cli.Ctx, s *Summary) error {
	dir, err := sessionDir(c, s.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return core.WriteJSONFile(filepath.Join(dir, "summary.json"), s)
}

// LoadSummary reads one stored session.
func LoadSummary(c *cli.Ctx, id string) (*Summary, error) {
	dir, err := sessionDir(c, id)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("benchmark %s not found (see 'cs2opt benchmark list')", id)
	}
	if err != nil {
		return nil, err
	}
	var s Summary
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("benchmark %s summary is corrupt: %w", id, err)
	}
	return &s, nil
}

// ListSummaries returns stored sessions newest first.
func ListSummaries(c *cli.Ctx) ([]*Summary, error) {
	ents, err := os.ReadDir(benchRoot(c))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Summary
	for _, e := range ents {
		if !e.IsDir() || !idRe.MatchString(e.Name()) {
			continue
		}
		if s, err := LoadSummary(c, e.Name()); err == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// minFramesP01 is the frame count below which P0.1 rests on fewer than three frames.
const minFramesP01 = 3000

// analyzeFile parses a PresentMon CSV into a Summary.
func analyzeFile(path, process string, o Options) (*Summary, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cp, err := ParseCSV(f, process)
	if err != nil {
		return nil, err
	}
	s := &Summary{Process: cp.Application, Columns: cp.Columns, Encoding: cp.Encoding, SwapChain: cp.SwapChain, OtherApps: cp.OtherApps,
		Metrics: Compute(cp.Frames, o)}
	if s.Metrics.Frames < minFramesP01 {
		s.Notes = append(s.Notes, fmt.Sprintf("only %d frames: P0.1 needs at least %d frames to mean anything", s.Metrics.Frames, minFramesP01))
	}
	if _, ok := cp.Columns["gpu"]; !ok {
		s.Notes = append(s.Notes, "no GPU-busy column: CPU/GPU-bound share unavailable")
	}
	return s, nil
}
