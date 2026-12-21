package bench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Pinned PresentMon console build. SHA-256 computed from the GitHub release
// asset on 2026-12-16 and matching GitHub's published asset digest.
const (
	PresentMonVersion = "2.6.1"
	PresentMonFile    = "PresentMon-2.6.1-x64.exe"
	PresentMonURL     = "https://github.com/GameTechDev/PresentMon/releases/download/v2.6.1/PresentMon-2.6.1-x64.exe"
	PresentMonSHA256  = "809c339627136cb618b1c702a330045614d90bed42a9a4c74f0d817d8142845a"
	PresentMonSize    = 980320
	// SessionName is fixed so --stop_existing_session can clean up a
	// capture orphaned by a crash (a per-run name would leak sessions).
	SessionName = "CS2Optimizer"
)

// ErrNoPresentMon means PresentMon was not found.
var ErrNoPresentMon = errors.New("PresentMon not found — run 'cs2opt tools fetch presentmon' (downloads the pinned, hash-verified v" + PresentMonVersion + " from GitHub) or set \"presentMonPath\" in config.json")

// toolsDir is Data\tools.
func toolsDir(c *cli.Ctx) string { return filepath.Join(c.Paths.Data, "tools") }

// pathEnv is swapped in tests.
var pathEnv = func() string { return os.Getenv("PATH") }

// Locate finds PresentMon: config override, the pinned file in Data\tools, then PATH.
func Locate(c *cli.Ctx) (string, string, error) {
	if p := c.Cfg.PresentMonPath; p != "" {
		if fileExists(p) {
			return p, "config presentMonPath", nil
		}
		return "", "", fmt.Errorf("presentMonPath %q does not exist", p)
	}
	if p := filepath.Join(toolsDir(c), PresentMonFile); fileExists(p) {
		return p, srcPinned, nil
	}
	for _, dir := range filepath.SplitList(pathEnv()) {
		for _, n := range []string{"PresentMon.exe", PresentMonFile, "PresentMon-x64.exe"} {
			if p := filepath.Join(dir, n); dir != "" && fileExists(p) {
				return p, srcPath, nil
			}
		}
	}
	return "", "", ErrNoPresentMon
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ToolStatus is the result of tools status.
type ToolStatus struct {
	Tool     string `json:"tool"`
	Found    bool   `json:"found"`
	Path     string `json:"path,omitempty"`
	Source   string `json:"source,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Pinned   bool   `json:"pinnedHashMatch"`
	Version  string `json:"version,omitempty"`
	Access   string `json:"access"`
	Note     string `json:"note,omitempty"`
	Download string `json:"download"`
}

// download is swapped in tests.
var download = func(ctx context.Context, url string, w io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "cs2opt")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	_, err = io.Copy(w, io.LimitReader(resp.Body, 64<<20))
	return err
}

// Fetch downloads the pinned PresentMon into Data\tools and verifies it.
// The file only appears under its final name after the hash matched.
func Fetch(c *cli.Ctx) (string, error) {
	dir := toolsDir(c)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	final := filepath.Join(dir, PresentMonFile)
	tmp, err := os.CreateTemp(dir, "presentmon-*.download")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := sha256.New()
	err = download(c, PresentMonURL, io.MultiWriter(tmp, h))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("download %s: %w", PresentMonURL, err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != PresentMonSHA256 {
		return "", fmt.Errorf("SHA-256 mismatch: got %s, expected %s — file discarded (not trusted)", got, PresentMonSHA256)
	}
	if err := os.Rename(tmpName, final); err != nil {
		return "", err
	}
	return final, nil
}

// AccessCheck reports whether PresentMon can start an ETW session.
var perfLogUser = isPerfLogUser

func accessText(c *cli.Ctx) (bool, string) {
	if c.Elevated {
		return true, "administrator"
	}
	if perfLogUser() {
		return true, "member of Performance Log Users"
	}
	return false, "needs administrator rights or membership in the 'Performance Log Users' group (ETW tracing)"
}

// CaptureArgs builds the PresentMon command line (flags verified with
// PresentMon 2.6.1 --help). Default metrics mode is used on purpose.
func CaptureArgs(process, outFile string, seconds, delay int) []string {
	a := []string{"--process_name", process, "--output_file", outFile, "--no_console_stats",
		"--stop_existing_session", "--session_name", SessionName}
	if delay > 0 {
		a = append(a, "--delay", fmt.Sprint(delay))
	}
	if seconds > 0 {
		a = append(a, "--timed", fmt.Sprint(seconds), "--terminate_after_timed")
	}
	return a
}

// psQuote quotes a value for a single-quoted PowerShell string.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// startBackground launches PresentMon detached (manual session) and returns its PID.
func startBackground(c *cli.Ctx, exe string, args []string) (int, error) {
	var quoted []string
	for _, a := range args {
		if strings.ContainsAny(a, " \t\"") {
			a = `"` + strings.ReplaceAll(a, `"`, `\"`) + `"`
		}
		quoted = append(quoted, psQuote(a))
	}
	script := "(Start-Process -FilePath " + psQuote(exe) + " -ArgumentList @(" + strings.Join(quoted, ",") +
		") -WindowStyle Hidden -PassThru).Id"
	out, err := core.PowerShell(c, c.Run, script)
	if err != nil {
		return 0, err
	}
	var pid int
	if _, err := fmt.Sscan(strings.TrimSpace(string(out)), &pid); err != nil || pid <= 0 {
		return 0, fmt.Errorf("could not start PresentMon (output %q)", strings.TrimSpace(string(out)))
	}
	return pid, nil
}

func runToolsStatus(c *cli.Ctx, args []string) error {
	if err := cli.Parse(c.Flags("tools status", "Shows helper tool availability."), args, false); err != nil {
		return err
	}
	st := ToolStatus{Tool: "PresentMon", Download: PresentMonURL}
	ok, why := accessText(c)
	st.Access = why
	if !ok {
		st.Access = "NOT available: " + why
	}
	p, src, err := Locate(c)
	if err == nil {
		st.Found, st.Path, st.Source = true, p, src
		if sum, err := fileSHA256(p); err == nil {
			st.SHA256 = sum
			st.Pinned = sum == PresentMonSHA256
			if st.Pinned {
				st.Version = PresentMonVersion
			}
		}
		if !st.Pinned {
			st.Note = "not the pinned build — its CSV columns are detected by header name anyway"
		}
	} else {
		st.Note = err.Error()
	}
	return c.Emit(st, func() {
		u := c.UI
		u.Header("Tools")
		found := map[bool]string{true: u.Green("found"), false: u.Yellow("missing")}[st.Found]
		u.KV([][2]string{{"PresentMon", found}, {"Path", orDash(st.Path)}, {"Source", orDash(st.Source)},
			{"SHA-256", orDash(st.SHA256)}, {"Pinned v" + PresentMonVersion, fmt.Sprint(st.Pinned)}, {"Capture rights", st.Access}})
		if st.Note != "" {
			u.Info("%s", st.Note)
		}
	})
}

func runToolsFetch(c *cli.Ctx, args []string) error {
	fs := c.Flags("tools fetch presentmon", "Downloads "+PresentMonURL+"\ninto Data\\tools and verifies the pinned SHA-256. Nothing is executed or installed.")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	if p := filepath.Join(toolsDir(c), PresentMonFile); fileExists(p) {
		if sum, _ := fileSHA256(p); sum == PresentMonSHA256 {
			c.UI.OK("PresentMon %s already present and verified: %s", PresentMonVersion, p)
			return nil
		}
	}
	c.UI.Info("source: %s (%d bytes)", PresentMonURL, PresentMonSize)
	c.UI.Info("expected SHA-256: %s", PresentMonSHA256)
	if !c.UI.Confirm("Download PresentMon from GitHub (Intel/GameTechDev) now?", c.Opts.Yes) {
		return cli.ErrCancelled
	}
	sp := c.UI.Spin("downloading PresentMon")
	p, err := Fetch(c)
	sp.Stop()
	if err != nil {
		return err
	}
	c.UI.OK("PresentMon %s saved and verified: %s", PresentMonVersion, p)
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// pinnedSHA is the expected hash of Data\tools\PresentMonFile (a variable
// only so tests can use a stub binary).
var pinnedSHA = PresentMonSHA256

// srcPinned is the Locate source label of the pinned download.
const srcPinned = "Data\\tools (pinned)"

// srcPath is the Locate source label of a PresentMon found through PATH.
const srcPath = "PATH"

// verifyBeforeRun re-hashes the pinned binary right before it is executed
// (elevated): Data\tools is user-writable, so a check at download time is
// not enough. Other sources are run with an explicit "unverified" note.
func verifyBeforeRun(c *cli.Ctx, exe, src string) (string, error) {
	if src == srcPath && c.Elevated {
		// Any program can put a PresentMon.exe into a PATH folder; do not hand
		// it administrator rights unless it is the pinned build.
		if sum, err := fileSHA256(exe); err != nil || sum != pinnedSHA {
			return "", fmt.Errorf("refusing to run %s from PATH as administrator: it is not the pinned PresentMon %s. Run 'cs2opt tools fetch presentmon', or set \"presentMonPath\" in config.json if you trust this file", exe, PresentMonVersion)
		}
		return "", nil
	}
	if src != srcPinned {
		return "PresentMon from " + src + " is not hash-verified (" + exe + ")", nil
	}
	sum, err := fileSHA256(exe)
	if err != nil {
		return "", err
	}
	if sum != pinnedSHA {
		return "", fmt.Errorf("refusing to run %s: SHA-256 %s does not match the pinned %s (file changed since download) — run 'cs2opt tools fetch presentmon' again", exe, sum, pinnedSHA)
	}
	return "", nil
}
