# Safety and rollback

## Principles

1. **Measure first.** Every command that changes something has a read-only analysis counterpart.
2. **Preview by default.** A command that changes the system only prints its plan (target, current value, new value). It changes nothing unless you pass `--apply`.
3. **Explicit confirmation.** With `--apply`, cs2opt still asks `Apply N change(s)? [y/N]`. `--yes` skips the question, for scripts. A non-interactive session without `--yes` is always refused.
4. **Administrator required for changes.** Analysis works without elevation. Applying needs an elevated terminal, so the rollback journal can live in an admin-only folder.
5. **Record before change.** The previous state is written and flushed to disk *before* anything is changed.
6. **Everything is reversible, or labelled as not reversible.** Actions that cannot be undone are marked in the plan, and their journal entry explains the manual undo.

## The journal

Location: `%ProgramData%\CS2Optimizer\journal\`. On every elevated run the owner (Administrators) and ACL of the whole `%ProgramData%\CS2Optimizer` folder are reset with `icacls` and well-known SIDs. Only Administrators (S-1-5-32-544) and SYSTEM (S-1-5-18) then have access, on any Windows display language. If the folder already exists but is owned by another account, for example a standard user who created it before any elevated run, it is **quarantined**: renamed to `CS2Optimizer.untrusted-<time>` and never read. A clean folder is then created.

Each command invocation is one *session* (`<timestamp>-<random>.json`). Each change is one entry:

```
pending  →  (change applied)  →  applied
         ↘  (apply failed)    →  reverted immediately (best effort) / failed
```

- **Interrupted operations.** If the process is killed between "pending" and "applied", the entry stays pending. `rollback` also reverts pending entries, and restoring a "before" state is idempotent, so no partial change is ever left unrecorded.
- **Absent values.** A registry value that did not exist before is recorded as *absent*, and rollback deletes it rather than writing a default.
- **Files.** A byte-exact copy goes into `<session>.files\` together with its SHA-256. Restore verifies the hash before writing, so a corrupted or tampered backup is never written back.
- **Entries that cannot be undone.** Deleted temp files, restore points, SFC/DISM repairs and Winsock/TCP-IP resets have no previous state to restore. Rollback explains what to do by hand, marks the entry `not-reversible` and does not list it again.
- **Retired changes.** A tweak or task that a newer version no longer offers stays on the restore list, so an old session can always be undone.
- **Unreadable sessions.** A journal file that is damaged or cannot be opened is named in a warning, with the reason, and skipped. It does not stop the rollback of the others.
- **Order.** Sessions are undone newest first, by their exact creation time.
- **Allowlist on restore.** Each change kind has a validator. Registry entries must sit under a key prefix a module has registered. File entries must be CS2/Steam config files (`localconfig.vdf`, `cs2_*.txt/.vcfg`, `autoexec.cfg`, `gamestate_integration_*.cfg`). Firewall rules must carry the `CS2OPT-Block-` prefix, and so on. A tampered journal therefore cannot be used to write arbitrary keys or files.

## Commands

```
cs2opt rollback                    list sessions and how many changes each can still revert
cs2opt rollback list --detail      every entry with its state
cs2opt rollback --last --apply     undo the most recent session
cs2opt rollback <id> --apply       undo one session
cs2opt rollback --all --apply      undo everything, newest first
```

Some settings take effect, or are undone, only after a reboot or a CS2 restart, for example HAGS or a Winsock reset. The plan says so.

## Restore points

`cs2opt windows restorepoint create` makes a Windows System Restore point. `optimize --apply` creates one first. It changes Windows settings only; CS2 launch options and video settings need `--cs2-settings`, and the power plan is never switched. If System Protection is disabled, cs2opt says so and continues only if you confirm. It never silently enables System Protection.

## Anti-cheat compatibility (VAC, FACEIT, Vanguard)

cs2opt **never**:

- injects code into CS2, reads or modifies game memory, or touches game binaries or `gameinfo.gi`;
- manipulates game packets, or blocks Steam login (CM) servers or anti-cheat services;
- installs kernel drivers. No WinRing0: it is on Microsoft's vulnerable driver blocklist;
- disables Defender, SmartScreen, VBS/HVCI/Memory Integrity, Secure Boot or TPM, or writes boot options (`bcdedit` is only read, to warn about debugging clock options);
- permanently disables Windows Update;
- changes mouse polling through undocumented methods.

What it does change is limited to documented OS settings (registry values, services, scheduled tasks, firewall rules, DNS, NIC properties, power plans) and Valve's own user config files. These are the same files the CS2 settings menu writes.

Neither Valve nor FACEIT publishes a list of approved tools, and neither says anything about PresentMon. cs2opt keeps to the rules above; that is a design rule, not a certificate. Run benchmarks on a local map, not in a match.

Process priority (IFEO `CpuPriorityClass`) is an OS feature, not a game modification. Because anti-cheat behaviour around it is unverified, it is offered only as an *experimental*, opt-in, measured change.

## What cs2opt will not do (and why)

| Request | Reason | Supported alternative |
|---|---|---|
| Edit the GPU V/F curve directly | Needs undocumented NVAPI calls | Guided MSI Afterburner workflow (`gpu undervolt --guide`), plus a documented clock/power efficiency profile |
| Read CPU temperature | Needs a kernel driver | HWiNFO alongside cs2opt; throttling is detected from clocks instead |
| Change monitor OSD (DyAc, Black eQualizer) | Not exposed through a documented API | `display analyze` shows what Windows can see; settings are listed for manual change |
| Change mouse polling rate | Set by mouse firmware or vendor software | `system mousetest` measures the actual report rate |
| Disable SystemResponsiveness / NetworkThrottlingIndex | Microsoft documents values below 10 as clamped to 20: a placebo | `recommend` offers restoring defaults if a guide changed them |

## Running elevated as a different account

If a standard user elevates with another administrator's credentials, the elevated process would normally see that administrator's HKCU and profile. cs2opt detects this case by comparing its own user with the owner of the desktop (`explorer.exe`) and then:

- redirects every HKCU registry read, write and rollback to `HKEY_USERS\<desktop user SID>`;
- refuses changes that act on the user profile beyond the registry (Store app removal, `%TEMP%` cleanup, Startup-folder entries), with an explanation. Run the terminal as administrator from the desktop user's own account for those.
