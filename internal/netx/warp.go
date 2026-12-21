package netx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
	"github.com/Zazzop/cs2opt/internal/journal"
)

const traceURL = "https://www.cloudflare.com/cdn-cgi/trace"

// ParseTrace parses Cloudflare's key=value trace output.
func ParseTrace(b []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return out
}

// warpOn reports WARP state from a trace ("on" and "plus" mean connected).
func warpOn(t map[string]string) bool {
	v := strings.ToLower(t["warp"])
	return v == "on" || v == "plus"
}

func warpCLIPath() string {
	pf := sys.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	p := filepath.Join(pf, "Cloudflare", "Cloudflare WARP", "warp-cli.exe")
	if sys.Stat(p) == nil {
		return p
	}
	return ""
}

func fetchTrace(ctx context.Context) (map[string]string, error) {
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	b, _, err := httpGet(cctx, traceURL, 1<<16)
	if err != nil {
		return nil, err
	}
	t := ParseTrace(b)
	if _, ok := t["warp"]; !ok {
		return nil, errors.New("unexpected trace response (no warp= field)")
	}
	return t, nil
}

// WarpResult is the result of `network warp`.
type WarpResult struct {
	Installed bool              `json:"installed"`
	CLIPath   string            `json:"cliPath,omitempty"`
	Connected *bool             `json:"connected,omitempty"` // from cdn-cgi/trace
	Colo      string            `json:"colo,omitempty"`
	CLIStatus string            `json:"cliStatus,omitempty"` // raw first line, version-dependent
	Compare   *WarpComparison   `json:"compare,omitempty"`
	Trace     map[string]string `json:"-"`
	Note      string            `json:"note"`
}

// WarpMeasurement is latency to one POP with a known WARP state.
type WarpMeasurement struct {
	Time  time.Time `json:"time"`
	POP   string    `json:"pop"`
	Relay string    `json:"relay"`
	WARP  bool      `json:"warp"`
	Stats Stats     `json:"stats"`
}

// WarpComparison holds the two sides (if both are known).
type WarpComparison struct {
	Off     *WarpMeasurement `json:"off,omitempty"`
	On      *WarpMeasurement `json:"on,omitempty"`
	Verdict string           `json:"verdict"`
}

const warpNote = "WARP tunnels your traffic (incl. CS2's UDP) to a Cloudflare location first; SDR already routes over Valve's backbone. " +
	"It only helps when your ISP's route to the relay is bad. Never assume it helps — compare against the POP you actually play on."

// warpVerdict applies the rule from docs/research/network.md §6:
// recommend only if the median improves by >= 5 ms and p95 and loss are
// not worse.
func warpVerdict(off, on Stats) string {
	if !off.Valid() || !on.Valid() {
		return "inconclusive: one side had no replies"
	}
	d := on.P50 - off.P50
	switch {
	case d <= -5 && on.P95 <= off.P95 && on.LossPct <= off.LossPct:
		return fmt.Sprintf("WARP was better here: median %.1f ms lower with no worse p95/loss — worth testing in real matches", -d)
	case d >= 5 || on.LossPct > off.LossPct || on.P95 > off.P95+5:
		return fmt.Sprintf("WARP was worse or riskier here (median %+.1f ms, loss %.1f%% vs %.1f%%) — keep it off for CS2", d, on.LossPct, off.LossPct)
	}
	return fmt.Sprintf("no meaningful difference (median %+.1f ms) — WARP is not worth it for CS2 on this connection", d)
}

func warpComparePath(c *cli.Ctx) (string, error) {
	dir, err := c.Paths.Sub("net")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "warp-compare.json"), nil
}

func measurePOP(c *cli.Ctx, pop string, count int, warp bool) (*WarpMeasurement, error) {
	tr := &targetResolver{c: c}
	ts, err := tr.resolve("pop:" + pop)
	if err != nil {
		return nil, err
	}
	series := probeSeries(c, ts, probeConfig{Count: count, Interval: 200 * time.Millisecond, Opts: PingOpts{Timeout: time.Second}})
	return &WarpMeasurement{Time: sys.Now(), POP: ts[0].POP, Relay: ts[0].Addr.String(), WARP: warp, Stats: ComputeStats(series[0])}, nil
}

// ---------------------------------------------------------------- toggle journal

const kindWarp = "netx-warp"

// WarpState is the journaled WARP connection state.
type WarpState struct {
	Connected bool   `json:"connected"`
	CLI       string `json:"cli"`
}

type warpHandler struct{}

func (warpHandler) Validate(e *journal.Entry) error {
	var b WarpState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Base(b.CLI), "warp-cli.exe") || !filepath.IsAbs(b.CLI) {
		return fmt.Errorf("unexpected WARP CLI path %q", b.CLI)
	}
	return nil
}

func (warpHandler) Revert(ctx context.Context, env journal.Env, e *journal.Entry) error {
	var b WarpState
	if err := json.Unmarshal(e.Before, &b); err != nil {
		return err
	}
	verb := "disconnect"
	if b.Connected {
		verb = "connect"
	}
	_, err := env.Run.Run(ctx, b.CLI, verb)
	return err
}

func runWarp(c *cli.Ctx, args []string) error {
	fs := c.Flags("network warp", "Detects Cloudflare WARP (install + cdn-cgi/trace) and compares latency to a CS2 POP.\n"+
		"--compare --pop X measures now and stores the result per WARP state; toggle WARP yourself and run it again\n"+
		"to get a before/after verdict. --toggle (with --apply) switches WARP via warp-cli and restores it afterwards.\n"+warpNote)
	compare := fs.Bool("compare", false, "measure latency to --pop and compare with the stored opposite-state measurement")
	pop := fs.String("pop", "", "SDR POP code to compare (the one you play on)")
	count := fs.Int("count", 30, "probes per measurement")
	toggle := fs.Bool("toggle", false, "use warp-cli to flip WARP, measure both states, then restore (needs --apply, admin)")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if (*compare || *toggle) && *pop == "" {
		return fmt.Errorf("%w: --compare/--toggle need --pop <code>", cli.ErrUsage)
	}
	if *count < 5 || *count > 500 {
		return fmt.Errorf("%w: --count must be 5..500", cli.ErrUsage)
	}
	res := WarpResult{Note: warpNote}
	res.CLIPath = warpCLIPath()
	res.Installed = res.CLIPath != ""
	if t, err := fetchTrace(c); err == nil {
		on := warpOn(t)
		res.Connected, res.Colo, res.Trace = &on, t["colo"], t
	} else {
		c.UI.Warn("cannot read %s: %v", traceURL, err)
	}
	if res.Installed {
		if out, err := c.Run.Run(c, res.CLIPath, "status"); err == nil {
			res.CLIStatus = firstLine(string(out))
		} else if errors.Is(err, core.ErrNotFound) {
			res.Installed = false
		}
	}
	switch {
	case *toggle:
		cmp, err := warpToggleCompare(c, &res, *pop, *count)
		if err != nil || cmp == nil {
			return err
		}
		res.Compare = cmp
	case *compare:
		if res.Connected == nil {
			return errors.New("WARP state unknown (trace unavailable); cannot label the measurement")
		}
		m, err := measurePOP(c, *pop, *count, *res.Connected)
		if err != nil {
			return err
		}
		res.Compare = storeAndCompare(c, m)
	}
	return c.Emit(res, func() { renderWarp(c, res) })
}

// storeAndCompare saves m and pairs it with the stored opposite state
// (same POP, within 24 h).
func storeAndCompare(c *cli.Ctx, m *WarpMeasurement) *WarpComparison {
	cmp := &WarpComparison{}
	stored := map[string]*WarpMeasurement{}
	p, err := warpComparePath(c)
	if err == nil {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &stored)
		}
	}
	key := func(warp bool) string { return fmt.Sprintf("%s/%v", m.POP, warp) }
	stored[key(m.WARP)] = m
	if p != "" {
		_ = core.WriteJSONFile(p, stored)
	}
	other := stored[key(!m.WARP)]
	if other != nil && m.Time.Sub(other.Time) > 24*time.Hour {
		other = nil
	}
	if m.WARP {
		cmp.On, cmp.Off = m, other
	} else {
		cmp.Off, cmp.On = m, other
	}
	if cmp.On != nil && cmp.Off != nil {
		cmp.Verdict = warpVerdict(cmp.Off.Stats, cmp.On.Stats)
	} else {
		state := "on"
		if m.WARP {
			state = "off"
		}
		cmp.Verdict = fmt.Sprintf("stored this measurement; now turn WARP %s (in the WARP app or 'warp-cli %s') and run the same command again", state, map[bool]string{true: "disconnect", false: "connect"}[m.WARP])
	}
	return cmp
}

func warpToggleCompare(c *cli.Ctx, res *WarpResult, pop string, count int) (*WarpComparison, error) {
	if !res.Installed {
		return nil, errors.New("warp-cli.exe not found (install Cloudflare WARP from https://one.one.one.one/ or use --compare and toggle manually)")
	}
	if res.Connected == nil {
		return nil, errors.New("WARP state unknown (trace unavailable); refusing to toggle")
	}
	orig := *res.Connected
	verb := map[bool]string{true: "disconnect", false: "connect"}[orig]
	plan := cli.Plan{Title: "Temporary WARP toggle for a latency comparison",
		Changes: []cli.Change{{Target: "Cloudflare WARP", From: onOff(orig), To: onOff(!orig) + " (temporary)", Note: "restored to " + onOff(orig) + " afterwards"}},
		Warning: "Your connection will briefly drop while WARP switches. Do not run this during a match."}
	ss, err := c.Gate(plan)
	if err != nil || ss == nil {
		return nil, err
	}
	first, err := measurePOP(c, pop, count, orig)
	if err != nil {
		return nil, err
	}
	var second *WarpMeasurement
	before := WarpState{Connected: orig, CLI: res.CLIPath}
	after := WarpState{Connected: !orig, CLI: res.CLIPath}
	err = ss.Do(c, kindWarp, "Cloudflare WARP", before, after, func() error {
		if _, err := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), res.CLIPath, verb); err != nil {
			return err
		}
		return waitWarp(c, !orig)
	})
	if err != nil {
		return nil, err
	}
	second, merr := measurePOP(c, pop, count, !orig)
	// Always restore, even when the measurement failed.
	restoreVerb := map[bool]string{true: "connect", false: "disconnect"}[orig]
	if _, rerr := c.Run.Run(core.WithTimeout(c, core.TimeoutChange), res.CLIPath, restoreVerb); rerr != nil {
		c.UI.Warn("could not restore WARP to %s: %v — run 'cs2opt rollback %s --apply'", onOff(orig), rerr, ss.ID)
	} else {
		_ = waitWarp(c, orig)
		c.UI.OK("WARP restored to %s", onOff(orig))
	}
	if merr != nil {
		return nil, merr
	}
	cmp := &WarpComparison{}
	if orig {
		cmp.On, cmp.Off = first, second
	} else {
		cmp.Off, cmp.On = first, second
	}
	cmp.Verdict = warpVerdict(cmp.Off.Stats, cmp.On.Stats)
	return cmp, nil
}

func waitWarp(c *cli.Ctx, want bool) error {
	for i := 0; i < 20; i++ {
		if t, err := fetchTrace(c); err == nil && warpOn(t) == want {
			return sys.Sleep(c, 3*time.Second) // let routes settle
		}
		if err := sys.Sleep(c, time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("WARP did not reach state %s within 20 s", onOff(want))
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

func renderWarp(c *cli.Ctx, r WarpResult) {
	c.UI.Header("Cloudflare WARP")
	state := "unknown"
	if r.Connected != nil {
		state = onOff(*r.Connected) + " (cdn-cgi/trace)"
	}
	kv := [][2]string{{"Installed", fmt.Sprint(r.Installed)}, {"WARP", state}}
	if r.Colo != "" {
		kv = append(kv, [2]string{"Cloudflare location", r.Colo})
	}
	if r.CLIStatus != "" {
		kv = append(kv, [2]string{"warp-cli status", r.CLIStatus})
	}
	c.UI.KV(kv)
	if cmp := r.Compare; cmp != nil {
		var rows [][]string
		for _, m := range []*WarpMeasurement{cmp.Off, cmp.On} {
			if m == nil {
				continue
			}
			s := m.Stats
			rows = append(rows, []string{onOff(m.WARP), m.POP, m.Relay, fmtMS(s.P50), fmtMS(s.P95), fmtMS(s.Jitter), fmt.Sprintf("%.1f%%", s.LossPct), m.Time.Format("15:04:05")})
		}
		c.UI.Table([]string{"WARP", "POP", "RELAY", "P50", "P95", "JITTER", "LOSS", "TIME"}, rows)
		c.UI.Info("%s", cmp.Verdict)
		c.UI.Info("%s", honestPingNote)
	}
	c.UI.Info("%s", r.Note)
}
