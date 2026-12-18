# Module implementation guide (internal)

Read this before adding code. The core engine is finished; modules plug into it.

## Toolchain
- Go is at `C:\Program Files\Go\bin` (not on PATH in new shells): in Bash run `export PATH="$PATH:/c/Program Files/Go/bin"` first.
- Module path `github.com/Zazzop/cs2opt`. **The only allowed dependency is `golang.org/x/sys`.** No cobra, no wmi libs, no cgo.
- Before reporting done, run: `go build ./... && go vet ./... && go test ./internal/<yourpkg>/...`
- Never edit `go.mod`/`go.sum`, `internal/core`, `internal/cli`, `internal/journal`, `internal/advice`, `internal/app` or another agent's package. If you need a core change, describe it in your final report instead.

## Package contract
- One package per module under `internal/<name>` (for example `internal/gpu` or `internal/netx`).
- It exports `func Commands() []*cli.Command`; the lead wires it into `internal/app`.
- Command paths are space-separated (`"network dns test"`). Each command parses its flags with `fs := c.Flags("network dns test", "extra help"); ...; if err := cli.Parse(fs, args, false); err != nil { return err }`.
- Read-only analysis checks register in `init()` with `advice.Register(advice.Check{Name, Module, Slow, Run})`. They return `[]advice.Finding` with an evidence class (A–E), a severity, and a `Fix` naming the cs2opt command that remedies the finding. `scan`, `recommend` and `report` aggregate them.

## System access (mandatory)
- **Never** use `os/exec` directly. Use `c.Run.Run(ctx, exe, args...)`, or `core.PowerShell` / `core.PowerShellJSON(c, c.Run, script, &out)`. `PowerShellJSON` appends `| ConvertTo-Json` and accepts both one object and an array.
- Use `c.Reg` (core.Registry) for the registry. Never call x/sys/registry directly.
- Direct Win32 API calls through x/sys/windows (IcmpSendEcho, PDH, EnumDisplaySettings, Raw Input) are allowed. Put them behind a small interface so the logic can be tested without them; for example an `ICMP` interface with a fake.
- **The Windows display language may be Turkish or anything else.** Do not parse localized text output (netsh, schtasks, sfc, powercfg names). Prefer CIM/JSON, Win32 APIs, GUIDs and numeric values. If parsing is unavoidable, write a unit test with a Turkish sample. Compare strings with `strings.EqualFold`, never ToLower+== on user data.
- If a dependency is missing (`errors.Is(err, core.ErrNotFound)`), explain what is missing and how to get it. Never crash.

## Changing the system (mandatory pattern)
```go
plan := cli.Plan{Title: "...", Changes: []cli.Change{{Target:..., From:..., To:..., Note:...}}, Warning: "..."}
ss, err := c.Gate(plan)        // shows preview; returns nil,nil unless --apply + admin + confirmed
if err != nil || ss == nil { return err }
_, err = journal.SetRegistry(c, ss, c.Reg, hive, path, name, core.Dword(1))   // registry
err = journal.WriteFile(c, ss, path, data)                                    // files (byte-exact backup)
err = ss.Do(c, "yourkind", target, before, after, func() error { ... })       // anything else
```
- For registry keys, call `journal.AllowRegistry(hive, pathPrefix)` in `init()` for every key prefix you manage; anything else is refused. For files, call `journal.AllowFile(pred)`.
- For a custom kind, call `journal.Register("kind", handler)` in `init()`. Its `Validate` is an allowlist check: a rule-name prefix, an adapter name pattern, a service in your curated list, and so on. Its `Revert` restores `Before` and must be idempotent.
- A non-reversible action (Appx removal, pnputil device removal, SFC) still goes through `c.Gate`. Record it with a handler whose `Revert` returns an error that explains how to undo it manually.
- **Tests and the agent itself must never apply changes to this PC.** No firewall rules, DNS changes, services, powercfg, nvidia-smi writes, pnputil, restore points or SFC/DISM runs. Unit tests use `cli.NewTestCtx(t.TempDir(), input, interactive)`, which provides a fake runner, fake registry and temp dirs. Read-only integration tests that touch the real system go in `*_integration_test.go` with `//go:build integration`.

## Output
- Results are structs with json tags. Call `c.Emit(result, func(){ ...human rendering with c.UI.Header/Table/KV... })`. Tabular results implement `CSV() ([]string, [][]string)` so `--out x.csv` works.
- Status lines: `c.UI.Info/OK/Warn/Fail` (stderr). Long work: `sp := c.UI.Spin("msg"); defer sp.Stop()` or `c.UI.Progress`.
- Respect `c.Done()` (Ctrl+C) in loops.
- Honesty rules: never print a number you did not measure. Label synthetic or derived values as such. If something can't be done through a documented interface, print the limitation and the supported alternative instead of faking it.

## Tests required per module
- Parsers, with fixtures in `testdata/`.
- Analysis logic, with fake runner/registry outputs.
- Plan building: correct `From`/`To`, and no-op when already optimal.
- Safety: preview by default (nothing written to the fake registry/runner without `Opts.Apply`), `ErrNeedAdmin` when not elevated, and rollback restores the previous state, using `journal.Open` on a temp dir together with `ss.Rollback`.
- Error paths: missing tool, malformed output, empty output.
