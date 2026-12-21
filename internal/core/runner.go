// Package core holds the cross-cutting building blocks every module uses:
// process execution, registry access, console UI, paths, logging and output.
package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

// Runner executes external programs. Modules never call os/exec directly so
// that tests can substitute FakeRunner and no test ever touches the system.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecError carries the exit code and stderr of a failed command.
type ExecError struct {
	Cmd      string
	ExitCode int
	Stderr   string
	Err      error
}

func (e *ExecError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if len(msg) > 400 {
		msg = msg[:400] + "..."
	}
	if msg == "" && e.Err != nil {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("%s failed (exit %d): %s", e.Cmd, e.ExitCode, msg)
}

func (e *ExecError) Unwrap() error { return e.Err }

// ErrNotFound is returned when the requested executable is not installed.
var ErrNotFound = errors.New("executable not found")

// ErrTimeout means that a program did not finish in time and was stopped.
var ErrTimeout = errors.New("no answer in time")

// Time limits for external programs. TimeoutDefault covers every read (WMI,
// powercfg, nvidia-smi): a healthy PC answers in seconds, and a stuck WMI
// provider must not freeze a scan. Slower jobs ask for more with WithTimeout.
const (
	TimeoutDefault = 60 * time.Second
	TimeoutSlow    = 3 * time.Minute  // large WMI queries, signature checks
	TimeoutChange  = 10 * time.Minute // changes: never cut one off early
	TimeoutSearch  = 30 * time.Minute // Windows Update search
	TimeoutRepair  = 4 * time.Hour    // SFC and DISM
)

type timeoutKey struct{}

// WithTimeout sets the time limit for the programs started with the returned
// context, in place of ExecRunner.Timeout. It does not end the context itself.
func WithTimeout(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, timeoutKey{}, d)
}

// TimeoutOf returns the limit set by WithTimeout, or def.
func TimeoutOf(ctx context.Context, def time.Duration) time.Duration {
	if d, ok := ctx.Value(timeoutKey{}).(time.Duration); ok {
		return d
	}
	return def
}

// waitDelay limits how long Run waits for a finished or stopped program's
// output pipes: a process it started may still hold them open.
const waitDelay = 5 * time.Second

// ExecRunner runs real processes with a hidden console window.
type ExecRunner struct {
	Timeout time.Duration // 0 = no limit
}

const createNoWindow = 0x08000000

func (r ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, fmt.Errorf("%s: %w", name, ErrNotFound)
	}
	limit := TimeoutOf(ctx, r.Timeout)
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, limit, ErrTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = waitDelay
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // the program itself succeeded; something it started kept the pipe
	}
	out := DecodeConsole(stdout.Bytes())
	if err != nil && errors.Is(context.Cause(ctx), ErrTimeout) {
		return out, &ExecError{Cmd: name, ExitCode: -1, Err: ErrTimeout,
			Stderr: fmt.Sprintf("no answer within %s, stopped (a Windows service it asks, often WMI, may be stuck: restart Windows and try again)", limit)}
	}
	if err != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		se := string(DecodeConsole(stderr.Bytes()))
		if se == "" {
			se = string(out)
		}
		return out, &ExecError{Cmd: name, ExitCode: code, Stderr: se, Err: err}
	}
	return out, nil
}

// DecodeConsole converts UTF-16LE output (sfc.exe, some DISM builds) into
// UTF-8. Anything else is returned unchanged.
func DecodeConsole(b []byte) []byte {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		return utf16leToUTF8(b[2:])
	}
	// Heuristic: ASCII text encoded as UTF-16LE has NUL in every odd byte.
	if len(b) >= 8 && len(b)%2 == 0 {
		zeros := 0
		for i := 1; i < len(b) && i < 400; i += 2 {
			if b[i] == 0 {
				zeros++
			}
		}
		sample := min(len(b), 400) / 2
		if sample > 0 && zeros*10 >= sample*9 {
			return utf16leToUTF8(b)
		}
	}
	return b
}

func utf16leToUTF8(b []byte) []byte {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return []byte(string(utf16.Decode(u)))
}

// PowerShell runs a Windows PowerShell 5.1 script (always present on
// Windows 10/11) with UTF-8 output. The script is passed with
// -EncodedCommand so no quoting issues can arise.
func PowerShell(ctx context.Context, r Runner, script string) ([]byte, error) {
	// PSModulePath is reset to the machine value: when cs2opt is started from
	// PowerShell 7 the inherited path makes powershell.exe 5.1 load PS7 module
	// copies and fail (Appx, ScheduledTasks, Security...).
	full := "$env:PSModulePath=[Environment]::GetEnvironmentVariable('PSModulePath','Machine');" +
		"$ErrorActionPreference='Stop';$ProgressPreference='SilentlyContinue';" +
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8;" + script
	return r.Run(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-EncodedCommand", EncodePS(full))
}

// EncodePS encodes a script for powershell -EncodedCommand (UTF-16LE base64).
func EncodePS(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// PowerShellJSON runs script, pipes it through ConvertTo-Json and decodes the
// result into v. If v points to a slice, a single JSON object is accepted and
// wrapped, which papers over PowerShell's scalar-unrolling behaviour.
func PowerShellJSON(ctx context.Context, r Runner, script string, v any) error {
	out, err := PowerShell(ctx, r, "@("+script+") | ConvertTo-Json -Depth 6 -Compress")
	if err != nil {
		return err
	}
	return DecodeJSONList(out, v)
}

// DecodeJSONList decodes JSON into v, wrapping a lone object into an array
// when v is a pointer to a slice. Empty output decodes to the zero value.
func DecodeJSONList(out []byte, v any) error {
	out = bytes.TrimSpace(bytes.TrimPrefix(out, []byte("\xef\xbb\xbf")))
	if len(out) == 0 {
		return nil
	}
	if out[0] == '{' && isSlicePtr(v) {
		out = append(append([]byte{'['}, out...), ']')
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("decode powershell json: %w", err)
	}
	return nil
}

func isSlicePtr(v any) bool {
	s := fmt.Sprintf("%T", v)
	return strings.HasPrefix(s, "*[]")
}

// FakeRunner is a deterministic Runner for tests. Responses are keyed by the
// command line ("name arg1 arg2"); PowerShell scripts are keyed by
// "ps:" + a substring of the decoded script.
type FakeRunner struct {
	Responses map[string]FakeResponse
	Calls     []string
	Limits    []time.Duration // time limit of each call (TimeoutDefault unless raised)
}

// FakeResponse is a canned output/error pair.
type FakeResponse struct {
	Out string
	Err error
}

func (f *FakeRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	line := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.Limits = append(f.Limits, TimeoutOf(ctx, TimeoutDefault))
	if name == "powershell.exe" && len(args) > 0 {
		script := decodePS(args[len(args)-1])
		f.Calls = append(f.Calls, "ps:"+script)
		for k, resp := range f.Responses {
			if strings.HasPrefix(k, "ps:") && strings.Contains(script, k[3:]) {
				return []byte(resp.Out), resp.Err
			}
		}
		return nil, fmt.Errorf("fake: no response for powershell script %q", truncate(script, 120))
	}
	f.Calls = append(f.Calls, line)
	if resp, ok := f.Responses[line]; ok {
		return []byte(resp.Out), resp.Err
	}
	for k, resp := range f.Responses {
		if strings.HasSuffix(k, "*") && strings.HasPrefix(line, strings.TrimSuffix(k, "*")) {
			return []byte(resp.Out), resp.Err
		}
	}
	return nil, fmt.Errorf("fake: %s: %w", line, ErrNotFound)
}

func decodePS(enc string) string {
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return enc
	}
	return string(utf16leToUTF8(b))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
