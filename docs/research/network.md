# CS2 Competitive Optimizer: Network Research (Subagent 2)

Researched 2026-12-16 on Windows 11 Enterprise build 26300. The machine runs as a **non-elevated** user with a tr-TR locale. It has an ASIX USB GbE adapter, an Intel AX201 Wi-Fi adapter, Fortinet and VMware virtual adapters, and a corporate LAN.

The raw fixture is `docs/research/sdrconfig-sample.json`: revision `1797368902`, 29,055 bytes, fetched today.

**Classes.** A = proven. B = hardware-dependent. C = neutral (no effect on CS2). D = possible regression. E = experimental.
**Labels.** "OBSERVED" means I tested it on this machine today. "UNVERIFIED" means I could not confirm it from a primary source.

---

**Corrections, 2026-12-21.** §7.5: Microsoft's table maps DSCP 46 to the Wi-Fi *video* queue, not voice ([RFC 8325](https://www.rfc-editor.org/rfc/rfc8325.html) describes the same default). Valve's own network code uses DSCP 45. A mark set on this PC only covers the upload.

## 0. TL;DR for the implementer

| # | Fact | Evidence |
|---|---|---|
| 1 | `GetSDRConfig` (appid 730) currently lists **54 POPs**. **45** of them have relays, for **220 relay IPv4 addresses** in total and **no IPv6**. **9 POPs have no `relays` key**, so they cannot be blocked. | OBSERVED, fixture |
| 2 | Valve relays **answer ICMP echo**: ams 47 ms, fra 40/41 ms, dxb 167 ms, 0% loss. `IcmpSendEcho2` works **without admin** (tested via P/Invoke, non-elevated). | OBSERVED |
| 3 | CS2 itself pings relays over **UDP** with an undocumented SDR protocol. ICMP RTT is an **approximation**. The ground truth is the CS2 console command `net_print_sdr_ping_times`. | engine strings + command dump (§1.5) |
| 4 | **Steam CM (login) servers are interleaved with relay IPs.** For example, ams relays are .36/.37/.40/.41 and netfilter CMs are 155.133.248.38/.39 (:27017), while websocket CMs are .42/.43. **Never aggregate relay IPs to CIDR or ranges.** Block exact /32s from the relay list only. Cross-check against both CM lists. Use `protocol=UDP` as defence in depth. | OBSERVED (§10) |
| 5 | Driver display names and values are **localized**. Here they came back in Turkish ("Paket Birleştirme"). Key all NIC logic on `RegistryKeyword`/`RegistryValue` and ifIndex/GUID, never on DisplayName or adapter Name. | OBSERVED |
| 6 | Interrupt moderation keywords differ by vendor. The ASIX adapter uses `IMR`, not `*InterruptModeration`. Expect vendor-specific keywords everywhere. | OBSERVED |
| 7 | Waveform's bufferbloat grade = **max(mean_down − mean_idle, mean_up − mean_idle)**. The cut-offs are A+ <5, A <30, B <60, C <200, D <400, F ≥400 ms. | Waveform JS bundle (§4) |
| 8 | `speed.cloudflare.com/__down?bytes=N` works without auth for **N ≤ 99,999,999**. At 100,000,000 it returns 403. `__up` accepts POST. `/meta` returns 403. | OBSERVED |
| 9 | `ipconfig /flushdns` **required elevation** on this build. `Clear-DnsClientCache` succeeded non-elevated. | OBSERVED |
| 10 | Most "network tweaks" (Nagle, TcpAckFrequency, autotuning, ECN, RSC, NetworkThrottlingIndex) **do not affect CS2 UDP traffic**. They are class C. | §7 |

---

## 1. CS2 networking and Steam Datagram Relay (SDR)

### 1.1 What SDR is (primary source)
- SDR is Valve's "virtual private gaming network". Traffic is relayed over Valve's backbone, and game server "IP addresses are never revealed". Traffic is authenticated, encrypted and rate-limited. https://partner.steamgames.com/doc/features/multiplayer/steamdatagramrelay
- Dedicated servers sit in "known data centers". Relays forward to the server's single UDP socket, and Valve "typically" uses the 30xxx range for `SDR_LISTEN_PORT`. Clients **never see the game server IP**; they only talk to relays. (Same URL.)
- `SDR_POPID` is a "3- or 4-letter alphanumeric code". (Same URL.)
- Clients obtain ping estimates through `ISteamNetworkingUtils`. The doc does **not** describe the probe protocol. https://partner.steamgames.com/doc/api/ISteamNetworkingUtils
- The SDR client is **not** in open-source GameNetworkingSockets ("only available on Steam ... the SDR relay service"). https://github.com/ValveSoftware/GameNetworkingSockets/blob/master/README.md
- The network config is about 26 KB of JSON. Valve says to refetch it roughly hourly and to keep a cached copy as a fallback. https://partner.steamgames.com/doc/features/multiplayer/steamdatagramrelay

**Implication.** The IPs in GetSDRConfig are relays (entry points), not game servers. A match hosted at a POP with no relays, such as `fsn` (Hetzner Falkenstein), is reached through another POP's relays.

### 1.2 Endpoint and JSON schema (from the fixture)
`GET https://api.steampowered.com/ISteamApps/GetSDRConfig/v1/?appid=730` returns HTTP 200 with no API key. The response is JSON at about 29 KB.

```jsonc
{
  "revision": 1797368902,            // uint32; changes when config changes; use as cache key
  "pops": {                          // map: popCode -> POP
    "ams": {
      "desc": "Amsterdam (Netherlands)",
      "geo": [4.9, 52.37],           // [LONGITUDE, LATITUDE]  (ams lon 4.9 / lat 52.37)
      "partners": 1,                 // int (see notes)
      "tier": 1,                     // int 0|1 (see notes)
      "aliases": ["..."],            // OPTIONAL []string (e.g. tyo: ["tyo1","tyo2","tyo3"])
      "relays": [                    // OPTIONAL; absent for 9 POPs
        { "ipv4": "155.133.248.36", "port_range": [27015, 27060] }   // [lo, hi] inclusive UDP
      ]
    }
  },
  "certs": ["<base64>", ...],        // 39 entries; signed relay certs (ignore)
  "p2p_share_ip": {"cn":20,"default":40,"ru":20},   // ignore
  "relay_public_key": "5AC884C1...", // hex; ignore
  "revoked_keys": "11146342570456886677",            // ignore
  "typical_pings": [["ams","dfra",6], ["ams","fra",5], ...],  // 203 triples [popA, popB, ms] = backbone inter-POP RTT
  "success": true
}
```

Suggested Go types:

```go
type SDRConfig struct {
    Revision     uint32                `json:"revision"`
    Pops         map[string]SDRPop     `json:"pops"`
    TypicalPings [][3]json.RawMessage  `json:"typical_pings"` // [string,string,number]
    Success      bool                  `json:"success"`
}
type SDRPop struct {
    Desc     string     `json:"desc"`
    Geo      [2]float64 `json:"geo"`      // [lon, lat]
    Partners int        `json:"partners"`
    Tier     int        `json:"tier"`
    Aliases  []string   `json:"aliases,omitempty"`
    Relays   []SDRRelay `json:"relays,omitempty"`
}
type SDRRelay struct {
    IPv4      string    `json:"ipv4"`
    PortRange [2]uint16 `json:"port_range"`
}
```

Field notes:
- **Relay objects contain only `ipv4` and `port_range`** (220 of 220). No `ipv6` field appeared in this revision. Parse defensively in case one is added later.
- **Port ranges vary by POP:** 27015–27060, 27015–27140, 27015–27078 (maa2), 27015–27044 (China carriers), and `sto` mixes two ranges. Always read them from the config and never hardcode.
- **`partners`** takes values 1, 2 and 3. All China (Perfect World) POPs are 2. hkg, sgp, syd, tyo and eat are 3. Everything else is 1. This looks like a **bitmask: 1 = Steam worldwide, 2 = China/Perfect World**. This is my inference and is **UNVERIFIED**. Use it only to hide `partners == 2` POPs from non-China users.
- **`tier`** takes values 0 and 1. Tier 0 = fra, sto2, hkg, sgp, gru, ord, syd, dxb, jnb, which look like backbone hubs. The meaning is **UNVERIFIED**; display it only.
- **`revision`** should be used to detect a stale cache. The tool should always refetch before building block rules, and fall back to the bundled fixture only for display.

### 1.3 POP table (revision 1797368902)
In this table, "Relays" is the number of relay IPv4 addresses and "—" means no `relays` key, so the POP cannot be blocked or pinged by IP.

| Code | Description | Relays | UDP port range | tier | partners | aliases |
|---|---|---|---|---|---|---|
| `ams` | Amsterdam (Netherlands) | 4 | 27015-27060 | 1 | 1 |  |
| `atl` | Atlanta (Georgia) | 4 | 27015-27140 | 1 | 1 |  |
| `ctu` | Alibaba Cloud Chengdu (China) | 0 | — | 1 | 2 |  |
| `dfw` | Dallas (Texas) | 4 | 27015-27140 | 1 | 1 |  |
| `dxb` | Dubai (United Arab Emirates) | 2 | 27015-27060 | 0 | 1 |  |
| `eat` | Wenatchee (Washington) | 0 | — | 1 | 3 | mwh |
| `eze` | Buenos Aires (Argentina) | 4 | 27015-27060 | 1 | 1 |  |
| `fra` | Frankfurt (Germany) | 16 | 27015-27140 | 0 | 1 |  |
| `fsn` | Hetzner Falkenstein (Germany) | 0 | — | 1 | 1 |  |
| `gru` | Sao Paulo (Brazil) | 6 | 27015-27060 | 0 | 1 |  |
| `gum` | Guam | 2 | 27015-27060 | 1 | 1 |  |
| `hel` | Hetzner Helsinki (Finland) | 0 | — | 1 | 1 | helm |
| `hkg` | Hong Kong | 10 | 27015-27060 | 0 | 3 |  |
| `iad` | Sterling (Virginia) | 4 | 27015-27140 | 1 | 1 |  |
| `jnb` | Johannesburg (South Africa) | 2 | 27015-27060 | 0 | 1 |  |
| `lax` | Los Angeles (California) | 4 | 27015-27140 | 1 | 1 |  |
| `lhr` | London (England) | 4 | 27015-27060 | 1 | 1 |  |
| `lim` | Lima (Peru) | 4 | 27015-27060 | 1 | 1 |  |
| `mad` | Madrid (Spain) | 4 | 27015-27060 | 1 | 1 |  |
| `ord` | Chicago (Illinois) | 4 | 27015-27140 | 0 | 1 |  |
| `par` | Paris (France) | 4 | 27015-27060 | 1 | 1 |  |
| `pek` | Alibaba Cloud Beijing (China) | 0 | — | 1 | 2 |  |
| `pvg` | Alibaba Cloud Shanghai (China) | 0 | — | 1 | 2 |  |
| `scl` | Santiago (Chile) | 2 | 27015-27060 | 1 | 1 |  |
| `sea` | Seattle (Washington) | 2 | 27015-27140 | 1 | 1 |  |
| `seo` | Seoul (South Korea) | 4 | 27015-27060 | 1 | 1 |  |
| `sgp` | Singapore | 6 | 27015-27060 | 0 | 3 |  |
| `sto` | Stockholm - Kista (Sweden) | 11 | 27015-27060 / 27015-27140 | 1 | 1 |  |
| `syd` | Sydney (Australia) | 4 | 27015-27140 | 0 | 3 |  |
| `tgd` | Tencent Guangzhou (China) | 0 | — | 1 | 2 |  |
| `tyo` | Tokyo Koto City (Japan) | 6 | 27015-27060 | 1 | 3 | tyo1,tyo2,tyo3 |
| `vie` | Vienna (Austria) | 6 | 27015-27060 | 1 | 1 |  |
| `waw` | Warsaw (Poland) | 6 | 27015-27140 | 1 | 1 |  |
| `bom2` | Mumbai (India) | 2 | 27015-27060 | 1 | 1 | bom |
| `maa2` | Chennai - Ambattur (India) | 2 | 27015-27078 | 1 | 1 | maa |
| `sto2` | Stockholm - Bromma (Sweden) | 10 | 27015-27060 | 0 | 1 |  |
| `dfra` | Datapacket Frankfurt (Germany) | 2 | 27015-27060 | 1 | 1 |  |
| `dvie` | Datapacket Vienna (Austria) | 2 | 27015-27060 | 1 | 1 |  |
| `dhel` | Datapacket Helsinki (Finland) | 0 | — | 1 | 1 |  |
| `ctum` | Alibaba Cloud Chengdu - Mobile (China) | 6 | 27015-27044 | 1 | 2 |  |
| `pekm` | Alibaba Cloud Beijing - Mobile (China) | 5 | 27015-27044 | 1 | 2 |  |
| `pvgm` | Alibaba Cloud Shanghai - Mobile (China) | 8 | 27015-27044 | 1 | 2 |  |
| `tgdm` | Tencent Guangzhou - Mobile (China) | 5 | 27015-27044 | 1 | 2 |  |
| `dsto` | Datapacket Stockholm (Sweden) | 0 | — | 1 | 1 |  |
| `dfjr` | Datapacket Fujairah (UAE) | 2 | 27015-27060 | 1 | 1 |  |
| `dlhr` | Datapacket London (England) | 2 | 27015-27060 | 1 | 1 |  |
| `ctut` | Alibaba Cloud Chengdu - Telecom (China) | 5 | 27015-27044 | 1 | 2 |  |
| `pekt` | Alibaba Cloud Beijing - Telecom (China) | 5 | 27015-27044 | 1 | 2 |  |
| `pvgt` | Alibaba Cloud Shanghai - Telecom (China) | 8 | 27015-27044 | 1 | 2 |  |
| `tgdt` | Tencent Guangzhou - Telecom (China) | 5 | 27015-27044 | 1 | 2 |  |
| `ctuu` | Alibaba Cloud Chengdu - Unicom (China) | 4 | 27015-27044 | 1 | 2 |  |
| `peku` | Alibaba Cloud Beijing - Unicom (China) | 5 | 27015-27044 | 1 | 2 |  |
| `pvgu` | Alibaba Cloud Shanghai - Unicom (China) | 8 | 27015-27044 | 1 | 2 |  |
| `tgdu` | Tencent Guangzhou - Unicom (China) | 5 | 27015-27044 | 1 | 2 |  |

City names come straight from `desc`. Do not maintain a separate city map. Codes are mostly IATA airport codes; `d*` = Datapacket, and suffixes `m`/`t`/`u` = China Mobile/Telecom/Unicom.

### 1.4 Latency probing of relays: what is legitimate

| Method | Works? | Notes | Class |
|---|---|---|---|
| ICMP echo to relay IPv4 | **Yes** (OBSERVED: 155.133.248.36 → 47 ms, 155.133.226.68 → 40 ms, 162.254.197.36 → 41 ms, 185.25.183.163 → 167 ms, 0% loss) | No admin needed via `IcmpSendEcho2`. The routers may rate-limit or deprioritize ICMP, so RTT ≈ the UDP path but is **not identical**. Ping 2–3 relays per POP and take the **minimum of the medians**. | A (as an estimate) |
| UDP SDR ping packet | Used by CS2 itself. A CS2 error string reads "All attempts to ping any relay in the worldwide network **via UDP** have failed" (https://csdb.gg/how-to-fix-failed-to-reach-any-official-servers-on-cs2/). The engine has a `SDRClient_*Ping*` convar family (SteamDatabase dump, below). | The protocol (`steamdatagram_messages_sdr.proto`) is **undocumented and not open source**. **Do not implement it.** Crafting Valve protocol packets is out of scope under the hard rules. | — (do not do) |
| TCP connect probe | Relays expose UDP only; no TCP port is documented. | Not available. | — |
| `typical_pings` | Gives the backbone RTT between POPs. | Useful to explain "you'll be relayed from X to Y". Not a client RTT. | C (info) |

**Honest method.** Measure ICMP RTT to each POP's relays, label it "ICMP estimate", and tell the user to confirm with `net_print_sdr_ping_times` in CS2.

### 1.5 Verifying the POP or route CS2 actually uses
Source: the SteamDatabase CS2 command and convar dump, https://github.com/SteamDatabase/GameTracking-CS2 (`DumpSource2/commands.txt` and `convars.txt`, fetched today).

| Console command / convar | Exists? | Description (verbatim from dump) |
|---|---|---|
| `net_print_sdr_ping_times` | **yes** (release) | "Print current ping times to SDR points of presence, and selected route" |
| `net_status` | yes | "Shows current network status" |
| `net_connections_stats` | yes | "Print detailed network statistics for each network connection" |
| `status` / `status_json` | yes | "Print connection status" / "Print status in JSON format" |
| `sdr` | yes, deprecated | "An old command that has been renamed to 'net_option'" |
| `net_option` | yes | "Get or set SteamNetworkingSockets options such as fake packet lag and loss" (**do not touch**) |
| `mm_dedicated_search_maxping` | convar, default 150, min 25, max 350 | "Longest preferred ping to dedicated servers for games" |
| `net_client_steamdatagram_enable_override` | convar, default 0 | "0: Use connect method requested by GC. >0: Always use SDR... <0: direct UDP" (**do not touch**) |
| `cl_hud_telemetry_net_detailed` | convar 0/1/2 | "Show breakdown network misdelivery (loss, late delivery, and peak jitter)" |
| `cl_ping`, `sdr ClientConnectedToRelay` | **not found** in the dump | Do not reference these. |

The `steamnetworkingsockets.dll` strings include "Primary router: %s" and "SDR RelayNetworkStatus: avail=%s config=%s anyrelay=%s" (https://raw.githubusercontent.com/SteamDatabase/GameTracking-CS2/master/game/bin/win64/steamnetworkingsockets_strings.txt). These are the console lines a user can read.

**The CLI cannot read CS2's console from outside without injecting**, and injecting is forbidden. Instead, instruct the user to run `net_print_sdr_ping_times` and optionally paste the output for parsing. The output format is **UNVERIFIED**, so parse leniently.

### 1.6 "Server picker" tools and how they work
- **YASP** (Go): https://github.com/dom1torii/yet-another-server-picker. Source: `internal/platform/firewall/firewall_windows.go`.
  - It runs `netsh advfirewall firewall add rule name=CS2_BLOCKLIST dir=out action=block remoteip=<comma list>`.
  - It uses **one rule, all protocols** and no `protocol=` argument.
  - Unblock is `netsh advfirewall firewall delete rule name=CS2_BLOCKLIST`.
  - It reads state by parsing the `RemoteIP:` line of `show rule`. That parsing is **locale-fragile**.
  - Pings use pro-bing with `SetPrivileged(true)`.
  - README caveats: you can still "get routed through the server you selected", and it recommends a high `mm_dedicated_search_maxping`.
- **FN-FAL113/cs2-server-picker** (https://github.com/FN-FAL113/cs2-server-picker) adds firewall policies blocking "game server relay ip addresses". It warns that "blocking too many servers can cause timeouts during match confirmation" and that relays may re-route you even mid-game.
- **Mechanism.** CS2 pings all relays over UDP. A blocked relay times out, so the client's ping location excludes that POP, and the GC avoids datacenters whose best route exceeds `mm_dedicated_search_maxping`. This is inferred from the SDR doc and tool behaviour; Valve does not document it (**UNVERIFIED**).
- **Risks:**

| Risk | Detail |
|---|---|
| Block all or most POPs | The game shows "Failed to reach any official servers" (https://csdb.gg/how-to-fix-failed-to-reach-any-official-servers-on-cs2/). **Hard guard: refuse to block if fewer than N reachable relay POPs would remain.** Suggest a minimum of 2 non-blocked POPs with RTT under 150 ms. |
| Indirect routing | A blocked POP's servers can still be reached via relays at another POP. Blocking does **not** guarantee avoidance and can produce **worse** routes (class D). |
| Stale IPs | Valve changes relays; `revision` changes. Rules must be rebuilt from a fresh config, and old rules removed. |
| Collateral to Steam login | CM servers share /24s with relays (§10). Exact /32 + UDP-only rules avoid this. |
| Policy | Valve has no official statement on relay blocking (**UNVERIFIED**). The rule only affects local outbound traffic; no game files or packets are touched. FACEIT servers are not SDR relays, so FACEIT is unaffected by design. |

Overall class for the POP blocker: **E**. It is opt-in and reversible, and the measurable gain applies only to users who are routinely matched far away.

---

## 2. Windows Firewall rule management from Go

**Recommended rule shape: one rule per POP.**

```
netsh advfirewall firewall add rule name="CS2OPT-Block-fra" dir=out action=block protocol=UDP remoteip=155.133.226.68,155.133.226.70,... profile=any enable=yes description="CS2 Optimizer POP block rev 1797368902"
```

| Topic | Fact / recommendation | Source |
|---|---|---|
| Admin | All `netsh advfirewall ... add/delete/set` and `New/Remove-NetFirewallRule` calls need elevation. Reading with `Get-NetFirewallRule` works non-admin. | https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/netsh-advfirewall ; YASP needs elevation |
| remoteip syntax | Comma-separated, no spaces; accepts single IPs, CIDR, ranges, and keywords. | https://learn.microsoft.com/en-us/previous-versions/windows/it-pro/windows-server-2008-R2-and-2008/dd734783(v=ws.10) |
| List length | No documented maximum. The community reports about 8,000 characters per rule (cmd line) and caps as low as 346 IPs with `set rule`. The largest POP (fra) has 16 IPs (~250 chars), so **this is not a concern**. Keep each rule under ~500 IPs anyway. Go's `exec.Command` uses CreateProcess (32,767-char limit), not cmd.exe (8,191). | https://kaweah.freedombox.rocks/kiwix/content/stackoverflow.com_en_all_2023-11/questions/25283071/ (community) |
| Naming | Use the `CS2OPT-Block-<popcode>` prefix. `delete rule name=X` deletes **all** rules with that name, so a unique prefix is essential. Rollback = enumerate rules matching `CS2OPT-*` and delete them. | netsh docs above |
| Enumeration (locale-safe) | `Get-NetFirewallRule -DisplayName 'CS2OPT-*' \| Get-NetFirewallAddressFilter \| ConvertTo-Json`. Do **not** parse localized `netsh ... show rule` text, which YASP does. | https://learn.microsoft.com/en-us/powershell/module/netsecurity/get-netfirewallrule |
| PowerShell create | `New-NetFirewallRule -DisplayName 'CS2OPT-Block-fra' -Name 'CS2OPT-Block-fra' -Direction Outbound -Action Block -Protocol UDP -RemoteAddress @('155.133.226.68',...) -Profile Any -Group 'CS2 Optimizer'`. `-Group` lets rollback use `Remove-NetFirewallRule -Group 'CS2 Optimizer'`. | https://learn.microsoft.com/en-us/powershell/module/netsecurity/new-netfirewallrule |
| Native alternative | COM `HNetCfg.FwPolicy2` (INetFwPolicy2/INetFwRule) via go-ole avoids spawning processes. Optional. | https://learn.microsoft.com/en-us/windows/win32/api/netfw/nn-netfw-inetfwpolicy2 |
| Precondition | Rules have no effect if the profile is disabled or a third-party firewall owns filtering. Check `Get-NetFirewallProfile \| select Name,Enabled` first and warn. | https://learn.microsoft.com/en-us/powershell/module/netsecurity/get-netfirewallprofile |
| Verify | After adding a rule, ICMP to the blocked relays **still succeeds** with `protocol=UDP`, which is expected. Verify via rule enumeration, not ping. | design note |
| Precedence | Block rules override allow rules in Windows Firewall, so the user's allow rule for cs2.exe does not bypass this. | https://learn.microsoft.com/en-us/windows/security/operating-system-security/network-security/windows-firewall/rules |

Validation the Go code **must** do before adding a rule:
1. Each IP must parse as IPv4 and exist **exactly** in the freshly fetched SDR `relays[]` of the chosen POP.
2. No CIDR and no ranges.
3. The IP must not equal any address resolved from the Steam CM list (§10).
4. At least 2 relay-bearing POPs must remain unblocked.
5. Persist a manifest containing the rule names, the IPs and the config revision, for rollback.

---

## 3. Latency, jitter and loss measurement from Go (no admin)

### 3.1 ICMP API
| Item | Detail | Source |
|---|---|---|
| API | `iphlpapi.dll!IcmpCreateFile`, `IcmpSendEcho2` (IPv4), `Icmp6CreateFile`/`Icmp6SendEcho2` (IPv6), `IcmpCloseHandle`. Load with `windows.NewLazySystemDLL("iphlpapi.dll")`. | https://learn.microsoft.com/en-us/windows/win32/api/icmpapi/nf-icmpapi-icmpsendecho2 |
| No admin | **OBSERVED**: a non-elevated P/Invoke `IcmpSendEcho2` call to 155.133.226.68 returned `Status=0`, `RTT=40 ms` (×3). Raw `SOCK_RAW` ICMP needs admin; the ICMP helper API does not. | Test today; https://angryip.org/faq/pinging ; winping crate "does not require elevated permissions" https://docs.rs/crate/winping/latest |
| Reply struct (x64) | `ICMP_ECHO_REPLY`: `Address` u32 @0, `Status` u32 @4, `RoundTripTime` u32 @8 (**ms, integer**), `DataSize` u16 @12, `Reserved` u16 @14, `Data` ptr @16, `Options` IP_OPTION_INFORMATION @24. Buffer ≥ `sizeof(ICMP_ECHO_REPLY)+payload+8`. | https://learn.microsoft.com/en-us/windows/win32/api/ipexport/ns-ipexport-icmp_echo_reply |
| Resolution | `RoundTripTime` is whole milliseconds. Sub-ms jitter needs wall-clock timing around the synchronous call (QPC / `time.Now()` monotonic). Report both, and flag that the wall-clock figure includes API overhead (tens of µs). | same |
| Go option | `github.com/prometheus-community/pro-bing` on Windows requires `SetPrivileged(true)`. The README claims it works unelevated (**UNVERIFIED** here). The direct `IcmpSendEcho2` syscall is preferred because it is proven above and has no dependency. | https://github.com/prometheus-community/pro-bing |
| Traceroute without parsing | Call `IcmpSendEcho2` with `IP_OPTION_INFORMATION.Ttl = 1..30`. Status `IP_TTL_EXPIRED_TRANSIT (11013)` → hop address in `Address`. Locale-independent. | https://learn.microsoft.com/en-us/windows/win32/api/ipexport/ns-ipexport-ip_option_information |

### 3.2 Statistics (define them exactly and report them all)
| Metric | Definition | Use |
|---|---|---|
| RTT min / median / p95 / max | Over received replies | Headline = median. Spikes = p95/max. |
| Loss % | `100 × (sent − received) / sent`, with timeouts counted as lost. Use timeout = max(1000 ms, 3 × median). | |
| Jitter (primary) | **Mean absolute successive difference**: `mean(|RTT_i − RTT_{i−1}|)` over consecutive *received* pairs. This matches Cloudflare: "the average variation between consecutive RTT measurements". | https://blog.cloudflare.com/how-does-cloudflares-speed-test-really-work/ |
| Jitter (RFC 3550) | `J += (|D| − J)/16` with `D` = difference in transit-time deltas. Designed for one-way RTP streams with a smoothing gain of 1/16. If shown, apply it to RTT deltas and label it "RFC 3550-style". | https://www.rfc-editor.org/rfc/rfc3550#section-6.4.1 |
| Stddev | Population stddev of RTT. Mixes slow drift with jitter. Show it as secondary only. | — |
| IPDV | RFC 3393/5481 terminology for delay variation. | https://www.rfc-editor.org/rfc/rfc5481 |

Default probe: 50 pings at a 100 ms interval with 32-byte payloads, which takes 5 s. For "CS2-like" cadence, 64 pings at 15.6 ms is possible but floods; do not exceed 10 pps per target by default.

### 3.3 Gateway and egress-interface detection
| Method | Detail |
|---|---|
| **Preferred** | `iphlpapi!GetBestRoute2(nil, 0, nil, &dst, 0, &route, &src)` with `dst` = a relay IP or 1.1.1.1. It returns `NextHop` (the gateway) and `InterfaceIndex` (the real egress NIC, even with VPN or VM adapters present). https://learn.microsoft.com/en-us/windows/win32/api/netioapi/nf-netioapi-getbestroute2 |
| Alt | `GetIpForwardTable2(AF_INET)` → rows with `DestinationPrefix 0.0.0.0/0`, lowest `Metric` + interface metric. https://learn.microsoft.com/en-us/windows/win32/api/netioapi/nf-netioapi-getipforwardtable2 |
| PowerShell | `Get-NetRoute -DestinationPrefix 0.0.0.0/0 \| sort RouteMetric` or `Get-NetIPConfiguration -InterfaceIndex N` → `IPv4DefaultGateway.NextHop` (OBSERVED: 172.22.10.1 on ifIndex 4). |
| Text | `route print -4 0.0.0.0` works, but the column headers are localized. Avoid it. |

**Pitfall (OBSERVED).** Up adapters on this host include the Fortinet SSL VPN (reporting "100 Gbps", NdisPhysicalMedium 14), VMware VMnet1/8 (14) and Wi-Fi Direct virtual (9). Always choose the NIC via best-route, and confirm it with `Get-NetAdapter -Physical` / `HardwareInterface=True`.

### 3.4 tracert / pathping (fallback text parsing)
| Tool | Command | Duration | Output format (OBSERVED, English UI) |
|---|---|---|---|
| tracert | `tracert -d -w 500 -h 30 <ip>` | ≤ 30 hops × 3 × 0.5 s | `  1    <1 ms     1 ms    <1 ms  172.22.10.1` ; timeouts: `  2     *        *        *     Request timed out.` Regex: `^\s*(\d+)\s+((?:<?\d+ ms\|\*)\s+){3}(\S+)` |
| pathping | `pathping -n -q 100 -p 250 -h 30 <ip>` | Route discovery, then **hops × q × p** (≈ 25 s/hop at default q=100, p=250 ms; 30 hops ≈ 12.5 min) | Table `Hop  RTT    Lost/Sent = Pct  Lost/Sent = Pct  Address`. Hop lines: `  1    0ms     0/   5 =  0%     0/   5 =  0%  172.22.10.1`. Use small `-q` (e.g. 20). |

Reference: https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/pathping and https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/tracert

Both tools emit **localized** strings ("Request timed out."). Prefer the TTL-based `IcmpSendEcho2` traceroute from §3.1.

Interpretation rule: loss at an intermediate hop that does **not** persist to later hops is ICMP rate-limiting, not real loss. Only end-to-end loss counts. On this corporate network, hops 2+ never answered (OBSERVED), and the tool must handle this.

---

## 4. Bufferbloat (latency under load)

### 4.1 Waveform methodology
Source: the production JS bundle at https://www.waveform.com/tools/bufferbloat (`/tools/bufferbloat/assets/entry_v2-CNNFEkiB.js`, fetched today). The bundle hash will change over time.

| Parameter | Value (verbatim constants) |
|---|---|
| Phases | Idle (`LATENCY_MEASUREMENT_DURATION: 8` s), Download (`DOWNLOAD_DURATION: 20` s), Upload (`UPLOAD_DURATION: 20` s) |
| Probe interval | `PING_INTERVAL: 100` ms over `NUM_LATENCY_STREAMS: 6` connections. `IGNORE_FIRST_N_SECONDS: 4`, `IGNORE_N_LATENCIES: 3` |
| Load streams | `BANDWIDTH_NUM_STREAMS: 12` = `CF_SPEEDTEST: 6` (speed.cloudflare.com `/__down?bytes=` and `/__up`) + `CF_WORKERS: 6` (Waveform's own workers) |
| Aggregation | `BUFFERBLOAT_MEASUREMENT_METHOD: MEAN` (median on some browsers) |
| Grade formula | `down = mean(downlink) − mean(unloaded); up = mean(uplink) − mean(unloaded); max = max(down, up)`, then the first threshold with `max < until` |
| Thresholds | `{until:5,'A+'},{until:30,'A'},{until:60,'B'},{until:200,'C'},{until:400,'D'},{until:∞,'F'}`. UI text: "A+ Less than 5 ms ... F 400 ms or more" |
| Gaming criterion | "Low Latency Gaming": down > 10 Mbps, up > 3 Mbps, latency < 40 ms |
| Page note | "Your grade measures added latency under load. It does not grade your download speed, upload speed, or idle ping." |

### 4.2 Cloudflare speed test methodology
| Parameter | Value | Source |
|---|---|---|
| Loaded latency | Measured during downloads and uploads (`measureDownloadLoadedLatency`/`measureUploadLoadedLatency` = true). Probes every 400 ms (`loadedLatencyThrottle`), up to 20 points. A request only counts as "loading" if it lasts ≥ 250 ms (`loadedRequestMinDuration`). | https://raw.githubusercontent.com/cloudflare/speedtest/main/README.md |
| Percentiles | latency = p50 (`latencyPercentile` 0.5); bandwidth = p90 (`bandwidthPercentile` 0.9) | same |
| Sequence | 100 KB → … → 250 MB downloads. A full test can use ~200 MB of data. | same; https://www.cloudflare.com/speed-test/ |
| AIM scores | Bad / Poor / Average / Good / Great per use case (incl. gaming). The numeric rubric is not published on the docs page (**UNVERIFIED** thresholds). | https://developers.cloudflare.com/speed/aim/ |
| Ookla | Measures idle, download-loaded and upload-loaded latency. The exact aggregation is **UNVERIFIED** (no primary source fetched). | https://www.ispreview.co.uk/index.php/2022/05/ookla-move-to-improve-latency-testing-on-broadband-speedtest.html |

### 4.3 Load endpoints (OBSERVED today, unauthenticated)
| Endpoint | Result |
|---|---|
| `GET https://speed.cloudflare.com/__down?bytes=1000000` | 200, 1,000,000 B in 0.53 s |
| `GET .../__down?bytes=99999999` | 200 |
| `GET .../__down?bytes=100000000` (and above) | **403**. Cap: `bytes < 1e8`. |
| `GET .../__down?bytes=0` | 200. Headers: `CF-RAY: ...-FRA` (colo), `Server-Timing: cfL4;desc="?proto=TCP&rtt=46938&min_rtt=45921&..."` (server-side TCP RTT in µs, a free latency sample), `cf-meta-colo/asn/country`. |
| `POST https://speed.cloudflare.com/__up` (body 200 KB, `Content-Type: text/plain`) | 200 |
| `GET https://speed.cloudflare.com/meta` | 403 (do not depend on it) |
| Documented hosts | `speed.cloudflare.com`, `h3.speed.cloudflare.com`, `t0..t3.speed.cloudflare.com`. The docs describe **bearer-token** use for the Network Quality product. |

Sources: https://developers.cloudflare.com/network-quality/reference/measurement-endpoints/ and https://github.com/cloudflare/speedtest

Terms: no explicit permission or prohibition for third-party CLI use of the public endpoints was found. Waveform (a third party) uses them in production. This is **UNVERIFIED**, so:
- Identify the client honestly with `User-Agent: CS2-Competitive-Optimizer/<ver>`.
- Run the test only on explicit user request.
- Cap total data, e.g. ≤ 300 MB.
- Offer a user-supplied URL override.

### 4.4 Recommended CLI implementation
1. **Idle phase, 8 s.** ICMP every 100 ms to (a) the default gateway and (b) 1.1.1.1. Optionally use (c) the best relay from §1.4.
2. **Download phase, 15–20 s.** 8 parallel HTTP/1.1 or 2 streams, each looping `GET /__down?bytes=25000000`. Reuse connections and discard the body. Use 6–12 streams like Waveform; **8** is a good default. Keep ICMP probes running and drop the first 3–4 s.
3. **Upload phase, 15–20 s.** 8 streams looping `POST /__up` with a 10 MB body each. Generate the bytes once and reuse them.
4. **Compute** `Δdown = mean(down) − mean(idle)` and `Δup = mean(up) − mean(idle)`. Grade with Waveform thresholds on `max(Δdown, Δup)`. Also report p50 and p95 of each phase, and throughput (bytes / elapsed, p90 of 1 s windows).
5. **Attribute the cause.** If the gateway probe also inflates, the bloat is in the LAN or Wi-Fi (or the PC's own NIC queue). If only 1.1.1.1 inflates, the bloat is in the ISP or modem uplink. Gateway ICMP may be deprioritized on some routers, so flag this as a heuristic.
6. **Present it honestly.** Say "Bufferbloat grade (Waveform-compatible thresholds), measured to Cloudflare <colo>". Do not call it a Waveform result. A bad grade is fixed by **router SQM** (fq_codel/CAKE), not by Windows tweaks (https://www.bufferbloat.net/projects/bloat/wiki/What_can_I_do_about_Bufferbloat/). The tool cannot fix it, only diagnose it.

Class: diagnostic A. A remedy recommendation (enable SQM on the router) is A per bufferbloat.net, but it is outside the PC.

---

## 5. DNS

### 5.1 Resolver addresses
| Provider | IPv4 | IPv6 | Source |
|---|---|---|---|
| Cloudflare | 1.1.1.1, 1.0.0.1 | 2606:4700:4700::1111, 2606:4700:4700::1001 | https://developers.cloudflare.com/1.1.1.1/ip-addresses/ |
| Google | 8.8.8.8, 8.8.4.4 | 2001:4860:4860::8888, 2001:4860:4860::8844 | https://developers.google.com/speed/public-dns/docs/using |
| Quad9 (malware-blocking, DNSSEC) | 9.9.9.9, 149.112.112.112 | 2620:fe::fe, 2620:fe::9 | https://www.quad9.net/service/service-addresses-and-features |
| Quad9 unsecured | 9.9.9.10, 149.112.112.10 | 2620:fe::10, 2620:fe::fe:10 | same |
| Automatic | DHCP-provided (often the router) | RA/DHCPv6 | — |

### 5.2 Measuring resolution latency in Go
- **Preferred: build raw queries** with `golang.org/x/net/dns/dnsmessage`.
  - Send to `<resolver>:53` over a `net.DialUDP` socket, set `RD=1`, and time send → matching-ID reply. Use a 2 s timeout with 1 retry, and count a timeout as a failure.
  - This gives exact per-query timing with no OS cache and no Go resolver logic. https://pkg.go.dev/golang.org/x/net/dns/dnsmessage
- **Alternative:** `net.Resolver{PreferGo: true, Dial: func(ctx, _, _ string) (net.Conn, error) { return d.DialContext(ctx, "udp", "1.1.1.1:53") }}`.
  - The Go docs say "On Windows, in Go 1.18.x and earlier, the resolver always used C library functions", so this requires Go ≥ 1.19. https://pkg.go.dev/net
  - It adds search-list and AAAA logic noise. Prefer raw queries.

Query sets:

| Set | Names | Measures |
|---|---|---|
| Cached / popular | `steamcommunity.com`, `api.steampowered.com`, `store.steampowered.com`, `steamcdn-a.akamaihd.net`, `www.faceit.com` | Typical user-perceived latency (resolver cache hit) |
| Cache-busting | `<random16hex>.example.com` (NXDOMAIN), or random label under a domain you control | Resolver → authoritative recursion cost (worst case) |
| Metric | Median and p90 of 10 queries per name per resolver, plus failure %. Rank by median of the cached set, with a cache-miss tie-break. | |

Run IPv4 and IPv6 resolvers separately, and skip IPv6 if the host has no global IPv6 route (`GetBestRoute2` to 2606:4700:4700::1111 fails).

### 5.3 Reading and setting DNS (admin required for set)
| Action | Command | Notes |
|---|---|---|
| Read effective | `Get-DnsClientServerAddress -InterfaceIndex N -AddressFamily IPv4 \| ConvertTo-Json` | Shows effective servers but does **not** say whether they are static or DHCP. https://learn.microsoft.com/en-us/powershell/module/dnsclient/get-dnsclientserveraddress |
| Read static vs DHCP (backup) | Registry `HKLM\SYSTEM\CurrentControlSet\Services\Tcpip\Parameters\Interfaces\{GUID}`. `NameServer` (REG_SZ, static list; empty = DHCP) vs `DhcpNameServer`. IPv6: `...\Tcpip6\Parameters\Interfaces\{GUID}`. **Back up `NameServer` verbatim**, because restoring "static" when it was DHCP breaks roaming. | Registry layout from my own knowledge, not a fetched page (**UNVERIFIED**; check on a DHCP and a static host) |
| Set (PS) | `Set-DnsClientServerAddress -InterfaceIndex N -ServerAddresses ('1.1.1.1','1.0.0.1')` (IPv6 in a separate call with v6 addresses) | https://learn.microsoft.com/en-us/powershell/module/dnsclient/set-dnsclientserveraddress |
| Reset to DHCP (PS) | `Set-DnsClientServerAddress -InterfaceIndex N -ResetServerAddresses` | same |
| Set (netsh) | `netsh interface ipv4 set dnsservers name="<alias>" static 1.1.1.1 primary validate=no` then `netsh interface ipv4 add dnsservers name="<alias>" 1.0.0.1 index=2 validate=no` | Uses the localized alias, so prefer PS with `-InterfaceIndex`. netsh interface ipv4 context: https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/netsh-interface |
| Reset (netsh) | `netsh interface ipv4 set dnsservers name="<alias>" source=dhcp` | |
| Flush cache | `Clear-DnsClientCache`. **OBSERVED: works non-elevated.** `ipconfig /flushdns` returned "The requested operation requires elevation" on this build. | https://learn.microsoft.com/en-us/powershell/module/dnsclient/clear-dnsclientcache |

**Honesty statement for the UI.** DNS is only used to resolve names (Steam, matchmaking APIs, CDN) **before** a connection. CS2 game traffic goes to relay IPs, and relays are reached by IP from the SDR config, so DNS has **zero effect on in-match ping, jitter or loss**. Faster DNS can shave milliseconds off launcher or API calls. Class **C** for gameplay; **B** for snappier Steam UI on a bad ISP resolver.

Risks:
- Static DNS breaks captive portals and corporate split-DNS.
- It can bypass VPN DNS.
- Quad9's filtering can block domains.
- Always offer a one-command revert from the backup.
- Never change DNS on VPN or virtual adapters.

---

## 6. Cloudflare WARP

| Item | Detail | Source |
|---|---|---|
| CLI (current syntax) | `warp-cli registration new`, `warp-cli connect`, `warp-cli disconnect`, `warp-cli status`, `warp-cli mode <warp\|doh\|warp+doh\|dot\|warp+dot\|proxy\|tunnel_only>` (run `warp-cli mode --help` for the list), `warp-cli registration show`, `warp-cli tunnel protocol set MASQUE\|WireGuard` (case-sensitive; MASQUE is the default), `warp-cli tunnel stats` (added in the Windows 2025.2 line). Old 2023-era `register`/`set-mode` are **obsolete**. | https://developers.cloudflare.com/warp-client/setting-up/linux ; https://developers.cloudflare.com/cloudflare-one/changelog/warp |
| Mode names | `doh`, `warp+doh` are confirmed in the docs. Others are from `--help` (**UNVERIFIED**; parse `warp-cli mode --help` at runtime). | same |
| Path | `C:\Program Files\Cloudflare\Cloudflare WARP\warp-cli.exe` (with `warp-svc.exe` alongside). Also check `PATH`. Not installed on the test host. | https://developers.cloudflare.com/cloudflare-one/team-and-resources/devices/warp/download-warp/ |
| Detect connection (CLI-independent, **best**) | `GET https://www.cloudflare.com/cdn-cgi/trace`. Parse `warp=on\|plus\|off` and `colo=`. **OBSERVED** here: `warp=off colo=FRA`. | https://developers.cloudflare.com/warp-client/setting-up/linux |
| Detect via CLI | `warp-cli status` contains "Connected". Output wording is version-dependent (**UNVERIFIED**), so prefer the trace. Also detect the "CloudflareWARP" adapter with `Get-NetAdapter`. | |
| Admin | warp-cli talks to `warp-svc`; it does not need elevation (**UNVERIFIED**). Installation requires admin. | |

**CS2 implications.**
- In `warp` mode, CS2 UDP traffic is tunnelled through MASQUE (QUIC/HTTP3) or WireGuard to the nearest Cloudflare colo, then egresses to the Valve relay.
- SDR already selects a route over Valve's backbone. WARP adds encapsulation overhead and a Cloudflare hop.
- It helps only when the ISP's route to the relay is pathological (bad peering) and Cloudflare's route to Valve is better.
- It changes your apparent IP and region, and some POPs may become "farther".
- Class **E** (sometimes B for specific ISPs). Never auto-enable it.

**Before/after methodology.**
1. With WARP off, run ICMP to every relay of the 3 nearest POPs (50 pings each) and record median/p95/loss/jitter. Ask the user to record `net_print_sdr_ping_times`.
2. Run `warp-cli connect`, wait for `warp=on` in the trace, wait 5 s, and repeat the same probes. ICMP traverses WARP in `warp` mode; if a probe fails, mark it N/A.
3. Recommend WARP only if the median improves by ≥ 5 ms **and** p95 and loss do not get worse, for the POP the user actually plays on.
4. Run `warp-cli disconnect` to restore the original state (record whether WARP was on before).

---

## 7. NIC advanced properties and stack tunables

### 7.1 Reading and writing
- Read (non-admin, OBSERVED): `Get-NetAdapterAdvancedProperty -Name * -AllProperties | Select Name,InterfaceDescription,RegistryKeyword,RegistryValue,DisplayName,DisplayValue,ValidRegistryValues | ConvertTo-Json`. Use `-InterfaceDescription` or join on `InterfaceGuid` rather than localized names.
- Write (admin): `Set-NetAdapterAdvancedProperty -Name <alias> -RegistryKeyword '*EEE' -RegistryValue 0`. Per the docs, "Many advanced properties require restarting the network adapter". The cmdlet restarts it unless `-NoRestart` is passed, which means a **1–5 s link drop**. Never apply during a match. https://learn.microsoft.com/en-us/powershell/module/netadapter/set-netadapteradvancedproperty
- Backup = store `{InterfaceGuid, RegistryKeyword, RegistryValue}` before writing. Restore = set it back. `Reset-NetAdapterAdvancedProperty -RegistryKeyword X` restores the **driver default**, which may differ from the user's previous value. https://learn.microsoft.com/en-us/powershell/module/netadapter/reset-netadapteradvancedproperty
- Only write a keyword if it **exists** on that adapter and the target value is in `ValidRegistryValues`.
- Exclude virtual adapters entirely (VPN, VMware, Hyper-V vEthernet, WARP, Wi-Fi Direct, Bluetooth PAN).

### 7.2 Keyword catalogue
Standard `*` keywords come from https://learn.microsoft.com/en-us/windows-hardware/drivers/network/enumeration-keywords and https://learn.microsoft.com/en-us/windows-hardware/drivers/network/standardized-inf-keywords-for-power-management. Vendor keywords were observed or reported.

| Keyword | Values (std) | Vendor variants seen | CS2 relevance | Class |
|---|---|---|---|---|
| `*InterruptModeration` | 0 Disabled / 1 Enabled (default) | Intel: `ITR` (Interrupt Moderation **Rate**: Adaptive/Extreme/High/Medium/Low/Minimal/Off) (**UNVERIFIED** exact keyword); ASIX: `IMR` (OBSERVED: Middle {2}); Realtek: `*InterruptModeration` | MS: "Disable the Interrupt Moderation setting for network card drivers that require the lowest possible latency... can use more CPU time" (https://learn.microsoft.com/en-us/windows-server/networking/technologies/network-subsystem/net-sub-performance-tuning-nics). The gain is **microseconds** (MS: OS latency "measured in microseconds" vs transit "milliseconds"). djdallmann measured Intel CT DPC distributions shifting from ≤16 µs to ≤2 µs with Off, at 2.65 M vs 180 k interrupts under 900 Mbps load (https://djdallmann.github.io/GamingPCSetup/CONTENT/RESEARCH/NETWORK). At ~64–128 pps, moderation timers rarely bind. | **B/E**. Offer, don't default. Microsecond-level gain; more interrupts/CPU under downloads. |
| `*EEE` | 0 / 1 (default Enabled) | Realtek: `EEE`, `AdvancedEEE`, `EnableGreenEthernet`, `GigaLite`, `PowerSavingMode`; ASIX: `GreenEthernet` (OBSERVED); Intel: `EEELinkAdvertisement` (**UNVERIFIED** names beyond OBSERVED) | 802.3az LPI wake adds µs-scale latency per wake (IEEE Tw ≈ 4–16.5 µs for 1000BASE-T; **UNVERIFIED** figure). Some Realtek/switch combos show link flaps (anecdotal). | **B**. Disable is harmless (more watts); µs gain; fixes rare link issues. |
| Power saving (vendor) | — | Realtek `PowerSavingMode`, `ULPMode`/`*ULP` (Ultra Low Power), `GigaLite`, `S5WakeOnLan`; ASIX `SuspendLowPower`, `UsbPowerSave`, `*SelectiveSuspend`/`*SSIdleTimeout` (OBSERVED) | USB selective suspend on USB NICs can add wake delay after idle (**UNVERIFIED** magnitude). | **B** |
| `*FlowControl` | 0 Disabled / 1 Tx / 2 Rx / 3 Rx&Tx (**client default**) / 4 Auto | ASIX `FlowControlMode` (OBSERVED) | Pause frames only occur when the switch or NIC is congested. Disabling can cause drops instead of pauses. No documented latency benefit for low-pps UDP. | **C** (leave) |
| `*RSS` | 0 / 1 (default) | `*NumRssQueues`, `*MaxRssProcessors`, `*RssBaseProcNumber` | Keeps receive DPCs spread. Single-flow game traffic hashes to one core anyway. | **C**. Keep enabled (disabling = D). |
| `*RscIPv4` / `*RscIPv6` | 0 / 1 | — | **TCP-only** coalescing (https://learn.microsoft.com/en-us/windows-hardware/drivers/network/overview-of-receive-segment-coalescing). No effect on UDP. | **C** |
| `*UdpRsc` (URO) | 0 / 1 (default) | `netsh int udp show global` → "Receive Offload State : enabled" (OBSERVED on 26300) | Win11 24H2+. Coalesces same-flow UDP datagrams in one receive indication. Sockets not opting in get resegmented by the stack (https://learn.microsoft.com/en-us/windows-hardware/drivers/network/udp-rsc-offload). At game packet rates coalescing opportunities are rare. | **E**. No evidence either way; do not change by default. |
| `*ReceiveBuffers` / `*TransmitBuffers` | int (driver range, e.g. 80–2048 Intel; 256/512 Realtek) | — | MS: low receive buffers "results in dropped packets" under receive-intensive load. Raising costs RAM only. Helps if the user has drops during downloads plus gaming. | **B** (raise to max = safe) |
| `*SpeedDuplex` | 0 Auto (default), 1..10 fixed, or Mbps value ≥1000 | — | Forcing speed against an auto-negotiating switch causes **duplex mismatch** → massive loss. | **D**. Never force; only *report* a link below expected (e.g. 100 Mbps on a GbE NIC = bad cable). |
| `*JumboPacket` | 1514 (default), 4088, 9014… | ASIX `JumboPacket` | Internet path MTU is 1500; game packets are small. | **C/D** (leave at 1514) |
| `*LsoV2IPv4/IPv6` | 0 / 1 | — | TCP send offload. Irrelevant to UDP. MS recommends enabling static offloads even for low latency. | **C** (keep) |
| Checksum offloads `*UDPChecksumOffloadIPv4`, etc. | 0–3 | — | MS low-latency list: "Enable static offloads... UDP Checksums". | **C** (keep 3) |
| `*PMARPOffload`, `*PMNSOffload`, `*WakeOnMagicPacket`, `*WakeOnPattern`, `*ModernStandbyWoLMagicPacket`, `*DeviceSleepOnDisconnect` | 0 / 1 | — | Sleep and wake features only. No effect while awake. | **C** |
| `*PriorityVLANTag` | 0–3 (default 3) | — | Needed for 802.1p if DSCP/802.1p is used on LAN. | **C** (keep) |
| Wi-Fi: `*PacketCoalescing` | 0 / 1 | Intel AX201 (OBSERVED) | Packet coalescing filters broadcast/multicast in low-power states (https://learn.microsoft.com/en-us/windows-hardware/drivers/network/ndis-packet-coalescing). Unicast game traffic is not delayed. | **C** |
| Wi-Fi: `MIMOPowerSaveMode`, `uAPSDSupport`, `RoamAggressiveness`, `ThroughputBoosterEnabled`, `ChannelWidth*` | vendor | Intel (OBSERVED) | Roaming aggressiveness "Lowest" reduces roam scans on a single-AP home. Power-save modes may add latency. All are vendor-specific with **no primary measurements**. | **B/E** |

### 7.3 Adapter power management ("Allow the computer to turn off this device")
| Method | Detail | Source |
|---|---|---|
| `Disable-NetAdapterPowerManagement -Name <alias> [-NoRestart]` | "If no power parameters are specified then all power management features are disabled". This includes WoL, so pass the specific switches if wanted. Admin. | https://learn.microsoft.com/en-us/powershell/module/netadapter/disable-netadapterpowermanagement |
| `Get-NetAdapterPowerManagement` | **OBSERVED failure** non-elevated on both adapters: "A device attached to the system is not functioning." Must degrade gracefully. | test |
| WMI `root\wmi:MSPower_DeviceEnable` | Readable non-admin (OBSERVED). `InstanceName` = PnP device ID + `_0`; `Enable` bool = the "Allow the computer to turn off..." box. Set `Enable=false` via `Set-CimInstance` (admin). | No Microsoft Learn page found for this class (**UNVERIFIED**; OBSERVED readable here) |
| Registry `PnPCapabilities` | Under the adapter's class key `HKLM\SYSTEM\CurrentControlSet\Control\Class\{4d36e972-e325-11ce-bfc1-08002be10318}\00xx`. `24` (0x18) = no power-off. Device Manager writes `280` (0x118) when unchecked. Requires a reboot or adapter restart. | https://learn.microsoft.com/en-us/troubleshoot/windows-client/networking/power-management-on-network-adapter |

Gain: this prevents the NIC sleeping when idle or on battery. On desktops plugged into AC it is usually a no-op. Class **B** (laptops / USB NICs), safe and reversible.

### 7.4 Global TCP/IP settings: mostly irrelevant to CS2
CS2 match traffic is UDP via SDR (§1). TCP knobs only affect Steam downloads, web traffic and the CM connection.

| Setting | Show / set | CS2 effect | Class |
|---|---|---|---|
| Receive window autotuning | `netsh int tcp show global` (OBSERVED: normal) | TCP only. Disabling it **limits** TCP throughput (MS formula). | C (disabling = D for downloads) |
| RSS (global) | same (OBSERVED: enabled) | Keep. | C |
| RSC (global) | same (OBSERVED: enabled) | TCP only. | C |
| ECN | (OBSERVED: enabled) | TCP congestion signalling. Not used by CS2 UDP. | C |
| RFC 1323 timestamps | (OBSERVED: enabled) | TCP only. | C |
| Nagle / `TcpAckFrequency` / `TCPNoDelay` (registry per interface) | — | **TCP-only algorithms (RFC 896 / delayed ACK RFC 1122). They have no effect on UDP.** CS2 does not use TCP for gameplay. | **C. Do not ship as a "CS2 tweak".** |
| `NetworkThrottlingIndex` (HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Multimedia\SystemProfile) | default 10 | MMCSS throttles NDIS to "at most 10 packets per millisecond (10,000 packets per second)", **only while MMCSS multimedia playback threads are active** (https://learn.microsoft.com/en-us/archive/blogs/markrussinovich/vista-multimedia-playback-and-network-throughput). CS2 is ~64–128 pps, so it is 2 orders below the cap. djdallmann reports **higher NDIS DPC latency** when disabled. | **C** (setting 0xFFFFFFFF = C/D) |
| `SystemResponsiveness` | same key | CPU reservation for MMCSS, not networking. Values <10 are clamped to 20 (https://learn.microsoft.com/en-us/windows/win32/procthread/multimedia-class-scheduler-service). | C (CPU subagent's domain) |

### 7.5 QoS DSCP marking for cs2.exe
- Command (admin): `New-NetQosPolicy -Name 'CS2OPT-DSCP46' -AppPathNameMatchCondition 'cs2.exe' -IPProtocolMatchCondition UDP -DSCPAction 46 -NetworkProfile All -PolicyStore localhost`. DSCP range 0–63. If `-NetworkProfile` is omitted, the policy applies to all profiles. `ActiveStore` is non-persistent. Remove with `Remove-NetQosPolicy -Name 'CS2OPT-DSCP46' -Confirm:$false`. https://learn.microsoft.com/en-us/powershell/module/netqos/new-netqospolicy
- Caveats:
  - The MS example ties DSCP effectiveness to domain-joined adapters for `-NetworkProfile Domain`.
  - Community reports describe non-domain Windows 10/11 boxes **not** marking packets (https://kiwix.lema.org/serverfault.com_en_all_2023-11/questions/769843/cannot-set-dscp-on-windows-10-pro-via-group-policy).
  - Verify with a packet capture (pktmon: `pktmon start --capture` then check the TOS byte). **UNVERIFIED** whether marking works on non-domain Win11.
  - The ISP almost always bleaches or ignores DSCP beyond the home router, and SDR relays re-originate packets.
  - The benefit exists **only** if the user's own router prioritizes DSCP 46 on the upstream (e.g., OpenWrt SQM "diffserv4", some gaming routers).
- Class **B/E**. Ship as opt-in with a "router must honor DSCP" warning.

---

## 8. Link status, Wi-Fi vs Ethernet, Wi-Fi quality

### 8.1 Adapter facts (non-admin, OBSERVED)
`Get-NetAdapter | Select Name,InterfaceDescription,ifIndex,InterfaceGuid,Status,LinkSpeed,ReceiveLinkSpeed,TransmitLinkSpeed,MediaType,PhysicalMediaType,NdisPhysicalMedium,HardwareInterface,Virtual,ConnectorPresent,DriverProvider,DriverVersion | ConvertTo-Json`

Reference: https://learn.microsoft.com/en-us/powershell/module/netadapter/get-netadapter

| NdisPhysicalMedium | Meaning | Seen here |
|---|---|---|
| 0 | Unspecified (often virtual/VPN) | — |
| 9 | Native 802.11 (Wi-Fi) | Intel AX201 **and** Wi-Fi Direct virtual adapter |
| 10 | Bluetooth | BT PAN |
| 14 | 802.3 (Ethernet) | ASIX USB GbE **and** VMware VMnet1/8 **and** Fortinet VPN |

Enum: https://learn.microsoft.com/en-us/windows-hardware/drivers/network/oid-gen-physical-medium-ex (NDIS_PHYSICAL_MEDIUM). Classify **after** filtering `HardwareInterface -eq $true` / `Get-NetAdapter -Physical`, and pick the adapter carrying the default route.

Link warnings:
- Ethernet `LinkSpeed` < 1 Gbps on a GbE-capable NIC (`*SpeedDuplex` valid values include 6) → "check cable/port". This is a diagnosis only.
- Half duplex is shown only via `*SpeedDuplex` DisplayValue, so report it if present.

### 8.2 Wi-Fi quality
- **Preferred (locale-safe):** `wlanapi.dll` `WlanOpenHandle` → `WlanEnumInterfaces` → `WlanQueryInterface`:
  - `wlan_intf_opcode_current_connection` gives `WLAN_CONNECTION_ATTRIBUTES.wlanAssociationAttributes`: `wlanSignalQuality` 0–100, `ulRxRate`/`ulTxRate` in kbps, `dot11PhyType`, `dot11Ssid`, `dot11Bssid`.
  - `wlan_intf_opcode_rssi` gives LONG dBm.
  - `wlan_intf_opcode_channel_number` gives the channel.
  - Sources: https://learn.microsoft.com/en-us/windows/win32/api/wlanapi/nf-wlanapi-wlanqueryinterface and https://learn.microsoft.com/en-us/windows/win32/api/wlanapi/ns-wlanapi-wlan_association_attributes
- **Fallback:** `netsh wlan show interfaces`. The labels are localized by UI language; English here even with the tr-TR culture. Fields when connected: `Name, Description, GUID, Physical address, State, SSID, BSSID, Network type, Radio type (802.11ax...), Authentication, Cipher, Connection mode, Band, Channel, Receive rate (Mbps), Transmit rate (Mbps), Signal (NN%), Profile`. Parse `^\s*(.+?)\s*:\s(.*)$`. https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/netsh-wlan (field list from my own knowledge, **UNVERIFIED**; Band appears on newer builds).
- Signal quality → dBm approximation: `dBm ≈ quality/2 − 100` (Microsoft documents wlanSignalQuality 0 ≈ −100 dBm, 100 ≈ −50 dBm). Warn below −67 dBm or 70%.

### 8.3 Wi-Fi background scanning
| Option | Effect | Risks | Class |
|---|---|---|---|
| `netsh wlan set autoconfig enabled=no interface="<name>"` | Stops the WLAN AutoConfig service's auto-connect and periodic scans on that interface. Users report it removes periodic spikes (anecdotal: https://www.ghacks.net/?p=54335, https://learn.microsoft.com/en-us/answers/questions/4175032/ping-spike-every-5-seconds). Equivalent to `WlanSetInterface(wlan_intf_opcode_autoconf_enabled, FALSE)` (https://learn.microsoft.com/en-us/windows/win32/api/wlanapi/nf-wlanapi-wlansetinterface). | **No automatic reconnect** if the link drops. Cannot join other networks. The available-networks list goes stale. Reportedly re-enabled on reboot. One user reported higher average ping. Must re-enable with `enabled=yes`. | **D/E**. Only as a temporary "match mode" with guaranteed revert. |
| `WlanSetInterface(wlan_intf_opcode_background_scan_enabled, FALSE)` and `wlan_intf_opcode_media_streaming_mode TRUE` | Documented opcodes (same URL). Narrower than disabling autoconfig: the connection is kept and only background scans are suppressed. Persistence after `WlanCloseHandle`/process exit is **UNVERIFIED**; tools like WLAN Optimizer stay resident. | Must run as a resident process during play. | **E**. Preferred over autoconfig=no if implemented. |
| Recommend Ethernet | Removes Wi-Fi contention, retries and scans. | — | **A** |

---

## 9. Network reset commands

| Command | Admin? | Reboot? | Disconnects? | What it destroys | Class |
|---|---|---|---|---|---|
| `Clear-DnsClientCache` | **No** (OBSERVED) | No | No | DNS resolver cache | A (harmless) |
| `ipconfig /flushdns` | **Yes on this build** (OBSERVED: "requires elevation"); historically no | No | No | DNS cache | A |
| `ipconfig /release` + `/renew` | **Assume admin is required.** On this Enterprise/GPO build `/flushdns` already needed elevation. Not tested here, because it drops the link. | No | **Yes**, a few seconds; it kills active connections incl. Steam and a running match | DHCP lease (will usually get the same IP) | C (diagnostic only) |
| `Restart-NetAdapter -Name <alias>` | Yes | No | **Yes**, 2–10 s | Nothing persistent | C |
| `netsh winsock reset` | Yes | **Yes** ("restart the computer to complete") | Until reboot, partial | **Removes Winsock LSPs**: some VPN or old AV software breaks. | D |
| `netsh int ip reset [logfile]` | Yes | **Yes** | Yes | **Rewrites TCP/IP registry keys**. Loses static IPs, static DNS, and custom interface settings. | **D. Back up `Get-NetIPConfiguration`, `Get-NetIPAddress`, DNS registry first. Never one-click.** |
| `netsh int ipv6 reset` | Yes | Yes | Yes | Same for IPv6 | D |

Sources: https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/netsh-winsock and https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/ipconfig. Restart requirements per community guides: https://kb.wisc.edu/helpdesk/page.php?id=6653 and https://community.openvpn.net/openvpn/wiki/reset-network-tcp-ip-stack.

Policy: the tool should offer only DNS cache flush automatically. All others need explicit confirmation plus a warning, and are "repair" actions, not "optimizations".

---

## 10. Never-block allowlist and blocker safety

### 10.1 What must never be blocked
| Endpoint class | Examples / ports | Source |
|---|---|---|
| Steam client login / CM (websockets) | `GET https://api.steampowered.com/ISteamDirectory/GetCMListForConnect/v1/?cellid=0` → 77 endpoints today, **all `websockets`**, hostnames `cmp{1,2}-<dc>.steamserver.net`, ports **443, 27018–27024 (TCP)** | OBSERVED |
| Steam client login / CM (netfilter) | `...GetCMListForConnect/v1/?cellid=0&cmtype=netfilter` → 22 endpoints today, **raw IPv4:27017** (e.g. 162.254.197.38/.39/.54/.57, 155.133.248.38/.39, 155.133.226.74–78). The transport for netfilter CMs is **TCP and/or UDP** (SteamKit-style clients support both; **UNVERIFIED** which one Steam uses). | OBSERVED |
| Steam ports (official) | Login and downloads: HTTP 80, HTTPS 443, **UDP and TCP remote 27015–27050** | https://help.steampowered.com/en/faqs/view/2EA8-4D75-DA21-31EB |
| Steam Web API, config | `api.steampowered.com` (incl. GetSDRConfig, which CS2 fetches by HTTPS: "Unable to fetch network configuration by HTTPS") | csdb.gg article above |
| Content / CDN | `*.steamcontent.com`, `steamcdn-a.akamaihd.net`, `*.steamstatic.com`, `steamcommunity.com`, `store.steampowered.com` | community, **UNVERIFIED** exhaustive list |
| VAC | Runs inside the Steam client; no separate endpoint known. Blocking Steam = VAC issues. | **UNVERIFIED** |
| FACEIT client and AC | `FACEIT.exe`, `faceitclient.exe`, `FACEITService.exe`, faceit.com. FACEIT publishes no port or domain list. FACEIT servers are **not** SDR relays. | https://support.faceit.com/hc/en-us/articles/360014238819-Connection-issues (no list); community |

### 10.2 Key finding: CM and relay address overlap
CMs were resolved today and compared with the relay list. This rules out CIDR aggregation.

| CM host | CM IPv4 | Relay IPs in same /24 |
|---|---|---|
| cmp1/2-ams1 | 155.133.248.42 / .43 | 155.133.248.36, .37, .40, .41 (ams relays) |
| cmp1/2-sto1 | 162.254.198.68 / .69 | 162.254.198.41–51, .101–103, .156 (sto relays) |
| cmp1/2-sto2 | 155.133.252.68 / .69 | 155.133.252.37–89 (sto2 relays) |
| cmp1/2-vie1 | 146.66.155.84 / .85 | 146.66.155.66–73 (vie relays) |
| cmp1/2-waw2 | 155.133.230.68 / .69 | 155.133.230.100–121 (waw relays) |
| cmp1/2-tyo3 | 45.121.184.100 / .101 | 45.121.184.5–27 (tyo relays) |
| cmp1/2-fra1/fra2 | 155.133.250.x / 155.133.229.x | none (different /24) |
| netfilter fra1 | 162.254.197.38, .39, .54, .57 :27017 | **interleaved** with fra relays 162.254.197.36, .37, .43, .45, .52, .53, .55, .56 |
| netfilter fra | 155.133.226.74, .75, .76, .78 :27017 | **flank** fra relay 155.133.226.77 (other fra relays: .68, .70, .72, .84–.87) |
| netfilter ams1 | 155.133.248.38, .39 :27017 | **between** ams relays .37 and .40 |

No CM IP (websockets or netfilter) **equals** a relay IP today. But CMs sit inside relay ranges, even between consecutive relay addresses, so **any CIDR, range, or "nearby IP" block would cut Steam login**.

### 10.3 Allowlist strategy (implementation rules)
1. **Positive allowlist only.** The blocker accepts an IP only if it appears verbatim in `pops[<chosen>].relays[].ipv4` of a GetSDRConfig response fetched in the same session. Use the bundled fixture only as an offline display fallback, never to create rules.
2. **Exact /32**, IPv4 only. Reject CIDR, ranges and hostnames. Arbitrary user IPs are blocked by default; the user can override them only behind a `--i-know-what-im-doing` flag, which still runs check 4.
3. **`protocol=UDP`** on every rule, as **defence in depth**. Websocket CM, Web API and CDN traffic is TCP, so it stays unaffected. SDR is UDP (§1.4), so the block still works. Netfilter CMs (:27017) may use UDP, so UDP-only is **not** a guarantee. The real guarantee is rules 1, 2 and 4.
   - **Optional, stricter:** add `remoteport=<lo>-<hi>` from that relay's `port_range`.
   - **UNVERIFIED:** whether CS2 also probes relays outside `port_range`. Test in-game before adopting the port restriction.
4. **Deny-list cross-check.** Fetch GetCMListForConnect for **both** `cmtype=websockets` (the default; resolve the hostnames) and `cmtype=netfilter` (raw IPs). Refuse to block any IP in the union. If either fetch fails, refuse to create rules. Use these as a safety check only; never add them to the block list.
5. **Keep a minimum of reachable POPs.** Never block every relay-bearing POP. Require at least 2 unblocked POPs that answer ICMP. Warn that the 9 relay-less POPs cannot be selected or blocked.
6. **Rule hygiene:**
   - Use names `CS2OPT-Block-<pop>` in group `CS2 Optimizer`, with the config revision in the description.
   - On each run, diff against the current config and rebuild stale rules.
   - `unblock --all` removes the whole group.
   - Write the manifest to `%ProgramData%\CS2Optimizer\firewall.json`.
7. **Never touch** inbound rules, Steam or CS2 program allow rules, the firewall profile state, or any rule outside the group.

---

## 11. Summary classification table
Confidence key:
- **High** = OBSERVED or primary source.
- **Med** = primary source for the mechanism, but the effect on CS2 is inferred.
- **Low** = community or anecdotal evidence only.

The URLs are in the referenced section.

| Change | Mechanism | CS2 benefit | Downside | HW-dep | Reversible | Class | Confidence | See § |
|---|---|---|---|---|---|---|---|---|
| Relay ping matrix (ICMP) | IcmpSendEcho2 to SDR relays | Shows the best POP; diagnosis | ICMP ≠ SDR UDP exactly | No | n/a | A (diag) | High | 1.4, 3 |
| POP blocker (UDP /32 per POP) | Outbound firewall block | Avoid far POPs | Longer queues, indirect routes, match-confirm timeouts | No | Yes (group delete) | E | Med | 1.6, 2, 10 |
| Bufferbloat test | Load + latency probes | Identifies router SQM need | Uses ~100–300 MB | No | n/a | A (diag) | High | 4 |
| Router SQM advice | fq_codel/CAKE | Removes load-induced spikes | Router-side; slight throughput cap | Router | Yes | A | High | 4.4 |
| DNS change | Resolver swap | None in-match | Captive portals, VPN, filtering | No | Yes (registry backup) | C | High | 5 |
| WARP | Tunnel via Cloudflare | Only for bad ISP peering | Overhead, extra hop | ISP | Yes | E | Low | 6 |
| Interrupt moderation off | No IRQ coalescing | µs-level | CPU/interrupt load | Yes | Yes | B/E | Med | 7.2 |
| EEE / Green Ethernet off | No LPI | µs; avoids flaky links | +power | Yes | Yes | B | Low | 7.2 |
| NIC power-off disabled | No idle power-down | Avoids wake/drop on laptops | +power | Yes | Yes | B | Med | 7.3 |
| Receive buffers max | Larger ring | Fewer drops under load | RAM | Yes | Yes | B | Med | 7.2 |
| Flow control off | No pause frames | None shown | Drops instead of pauses | Yes | Yes | C | Med | 7.2 |
| RSS off | — | None | Worse CPU spread | — | Yes | D | Med | 7.2 |
| Force speed/duplex | — | None | Duplex mismatch | — | Yes | D | High | 7.2 |
| Jumbo frames | — | None | Fragment/MTU issues | — | Yes | C/D | Med | 7.2 |
| URO (`*UdpRsc`) off | No UDP coalescing | Unknown | Higher CPU at high UDP rates | Win11 24H2+ | Yes | E | Low | 7.2 |
| Nagle/TcpAckFrequency/TCPNoDelay | TCP only | **None** | — | — | — | C | High | 7.4 |
| TCP autotuning / ECN / RSC / timestamps | TCP only | **None** | Autotuning off slows downloads | — | Yes | C | High | 7.4 |
| NetworkThrottlingIndex = FFFFFFFF | MMCSS NDIS cap | **None** (64–128 pps ≪ 10k pps) | Reported higher NDIS DPC latency | — | Yes | C | Med | 7.4 |
| QoS DSCP 46 for cs2.exe | IP TOS marking | Only if the router honours DSCP | May not mark on non-domain PCs | Router | Yes | B/E | Low | 7.5 |
| WLAN autoconfig off | No scans / auto-connect | Removes scan spikes (anecdotal) | No auto-reconnect | Wi-Fi | Yes (must re-enable) | D/E | Low | 8.3 |
| Background-scan off (WlanSetInterface) | Scan suppression | Same, narrower | Resident process needed | Wi-Fi | Yes | E | Low | 8.3 |
| Use Ethernet | — | Removes Wi-Fi jitter and loss | Cable | — | — | A | High | 8.3 |
| winsock / int ip reset | Stack reset | Repair only | Loses static config; reboot | — | Partial | D | High | 9 |
| Clear-DnsClientCache | Cache flush | None (repair) | — | — | n/a | A (harmless) | High | 9 |

---

## 12. Open items (UNVERIFIED)
- Meaning of `tier` and `partners` in GetSDRConfig (bitmask inference for `partners`).
- Exact output format of `net_print_sdr_ping_times`, and whether CS2 probes relays outside `port_range`.
- Usage terms for unauthenticated `speed.cloudflare.com/__down|__up` by third-party CLIs.
- The Cloudflare AIM gaming rubric numbers, and Ookla's loaded-latency aggregation.
- Whether `New-NetQosPolicy` DSCP marking takes effect on non-domain Windows 11.
- Whether `WlanSetInterface` background-scan and streaming-mode settings persist after the handle closes.
- Exact Intel/Realtek vendor keyword names beyond those observed (`ITR`, `EEELinkAdvertisement`, `ULPMode`, `GigaLite`). Enumerate at runtime instead of hardcoding.
- warp-cli `status` output wording and the full `mode` list on the current Windows build.
