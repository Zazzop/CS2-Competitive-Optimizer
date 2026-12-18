package netx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/core"
)

// Valve's public SDR network config for CS2 (no API key needed).
const sdrConfigURL = "https://api.steampowered.com/ISteamApps/GetSDRConfig/v1/?appid=730"

// Steam CM (login server) directory. Both lists are fetched by the blocker
// so that it can refuse to block any login server address: CMs live inside
// the relay /24s (docs/research/network.md §10.2).
const (
	cmListWebsocketsURL = "https://api.steampowered.com/ISteamDirectory/GetCMListForConnect/v1/?cellid=0"
	cmListNetfilterURL  = "https://api.steampowered.com/ISteamDirectory/GetCMListForConnect/v1/?cellid=0&cmtype=netfilter"
)

// SDRConfig is the subset of GetSDRConfig we use.
type SDRConfig struct {
	Revision     uint64            `json:"revision"`
	Pops         map[string]SDRPop `json:"pops"`
	TypicalPings []json.RawMessage `json:"typical_pings,omitempty"`
	Success      bool              `json:"success"`
}

// SDRPop is one point of presence.
type SDRPop struct {
	Desc     string     `json:"desc"`
	Geo      []float64  `json:"geo"` // [longitude, latitude]
	Partners int        `json:"partners"`
	Tier     int        `json:"tier"`
	Aliases  []string   `json:"aliases,omitempty"`
	Relays   []SDRRelay `json:"relays,omitempty"`
}

// SDRRelay is one relay entry point (UDP).
type SDRRelay struct {
	IPv4      string   `json:"ipv4"`
	PortRange []uint16 `json:"port_range"`
}

// Lon/Lat accessors (geo is [lon, lat]; ams = [4.9, 52.37]).
func (p SDRPop) Lon() float64 {
	if len(p.Geo) < 2 {
		return math.NaN()
	}
	return p.Geo[0]
}

func (p SDRPop) Lat() float64 {
	if len(p.Geo) < 2 {
		return math.NaN()
	}
	return p.Geo[1]
}

// ChinaOnly reports POPs that only serve the Perfect World (China) realm.
// Inferred from the partners bitmask (1 = worldwide, 2 = China); UNVERIFIED.
func (p SDRPop) ChinaOnly() bool { return p.Partners&1 == 0 && p.Partners&2 != 0 }

// RelayAddrs returns the parsed, de-duplicated IPv4 relay addresses.
func (p SDRPop) RelayAddrs() []netip.Addr {
	seen := map[netip.Addr]bool{}
	var out []netip.Addr
	for _, r := range p.Relays {
		a, err := netip.ParseAddr(strings.TrimSpace(r.IPv4))
		if err != nil || !a.Is4() || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out
}

// ParseSDRConfig decodes and validates a GetSDRConfig response.
func ParseSDRConfig(b []byte) (*SDRConfig, error) {
	var cfg SDRConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("SDR config is not valid JSON: %w", err)
	}
	if !cfg.Success {
		return nil, errors.New("SDR config response reports success=false")
	}
	if len(cfg.Pops) == 0 {
		return nil, errors.New("SDR config contains no POPs")
	}
	for code, p := range cfg.Pops {
		for _, r := range p.Relays {
			a, err := netip.ParseAddr(r.IPv4)
			if err != nil || !a.Is4() {
				return nil, fmt.Errorf("SDR config: POP %s has invalid relay address %q", code, r.IPv4)
			}
		}
	}
	return &cfg, nil
}

// Codes returns POP codes sorted alphabetically.
func (c *SDRConfig) Codes() []string {
	out := make([]string, 0, len(c.Pops))
	for k := range c.Pops {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RelayCodes returns the codes of POPs that list relays.
func (c *SDRConfig) RelayCodes() []string {
	var out []string
	for _, k := range c.Codes() {
		if len(c.Pops[k].RelayAddrs()) > 0 {
			out = append(out, k)
		}
	}
	return out
}

// Resolve maps a code or alias (case-insensitive) to the canonical code.
func (c *SDRConfig) Resolve(code string) (string, bool) {
	code = strings.TrimSpace(code)
	for k, p := range c.Pops {
		if strings.EqualFold(k, code) {
			return k, true
		}
		for _, a := range p.Aliases {
			if strings.EqualFold(a, code) {
				return k, true
			}
		}
	}
	return "", false
}

// TypicalPing is one backbone latency entry [popA, popB, ms].
type TypicalPing struct {
	A, B string
	MS   int
}

// Typical decodes typical_pings, skipping malformed entries.
func (c *SDRConfig) Typical() []TypicalPing {
	var out []TypicalPing
	for _, raw := range c.TypicalPings {
		var t []json.RawMessage
		if json.Unmarshal(raw, &t) != nil || len(t) != 3 {
			continue
		}
		var a, b string
		var v float64
		if json.Unmarshal(t[0], &a) != nil || json.Unmarshal(t[1], &b) != nil || json.Unmarshal(t[2], &v) != nil {
			continue
		}
		out = append(out, TypicalPing{a, b, int(v)})
	}
	return out
}

// haversineKm is the great-circle distance between two lat/lon points.
func haversineKm(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLon := (lon2 - lon1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(a)))
}

// ---------------------------------------------------------------- fetching

// httpGet fetches url with the tool's User-Agent and a size cap.
func httpGet(ctx context.Context, url string, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := sys.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.Header, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return b, resp.Header, err
}

// sdrCache is the on-disk cache (Data\net\sdrconfig.json).
type sdrCache struct {
	Fetched time.Time       `json:"fetched"`
	Raw     json.RawMessage `json:"raw"`
}

// SDRSource describes where a config came from.
type SDRSource struct {
	Fresh   bool      `json:"fresh"`
	Fetched time.Time `json:"fetched"`
	Note    string    `json:"note,omitempty"`
}

func sdrCachePath(c *cli.Ctx) (string, error) {
	dir, err := c.Paths.Sub("net")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sdrconfig.json"), nil
}

// loadSDR fetches the live config (caching it). When the fetch fails and
// allowCache is set, the cached copy is used and labelled as such.
func loadSDR(c *cli.Ctx, allowCache bool) (*SDRConfig, SDRSource, error) {
	ctx, cancel := context.WithTimeout(c, 20*time.Second)
	defer cancel()
	b, _, ferr := httpGet(ctx, sdrConfigURL, 4<<20)
	if ferr == nil {
		cfg, perr := ParseSDRConfig(b)
		if perr == nil {
			now := sys.Now()
			if p, err := sdrCachePath(c); err == nil {
				_ = core.WriteJSONFile(p, sdrCache{Fetched: now, Raw: b})
			}
			return cfg, SDRSource{Fresh: true, Fetched: now}, nil
		}
		ferr = perr
	}
	if !allowCache {
		return nil, SDRSource{}, fmt.Errorf("cannot fetch Valve SDR config: %w", ferr)
	}
	cfg, src, err := loadSDRCache(c)
	if err != nil {
		return nil, SDRSource{}, fmt.Errorf("cannot fetch Valve SDR config (%v) and no usable cache: %w", ferr, err)
	}
	src.Note = fmt.Sprintf("offline: using cached config from %s (fetch failed: %v)", src.Fetched.Format("2006-01-02 15:04"), ferr)
	return cfg, src, nil
}

func loadSDRCache(c *cli.Ctx) (*SDRConfig, SDRSource, error) {
	p, err := sdrCachePath(c)
	if err != nil {
		return nil, SDRSource{}, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, SDRSource{}, err
	}
	var sc sdrCache
	if err := json.Unmarshal(b, &sc); err != nil {
		return nil, SDRSource{}, fmt.Errorf("cache corrupt: %w", err)
	}
	cfg, err := ParseSDRConfig(sc.Raw)
	if err != nil {
		return nil, SDRSource{}, err
	}
	return cfg, SDRSource{Fetched: sc.Fetched}, nil
}

// ---------------------------------------------------------------- CM list

// CMEndpoint is one Steam CM server entry.
type CMEndpoint struct {
	Endpoint string `json:"endpoint"`
	Type     string `json:"type"`
	DC       string `json:"dc"`
}

// ParseCMList decodes GetCMListForConnect.
func ParseCMList(b []byte) ([]CMEndpoint, error) {
	var r struct {
		Response struct {
			Serverlist []CMEndpoint `json:"serverlist"`
			Success    bool         `json:"success"`
		} `json:"response"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("CM list is not valid JSON: %w", err)
	}
	if len(r.Response.Serverlist) == 0 {
		return nil, errors.New("CM list is empty")
	}
	return r.Response.Serverlist, nil
}

// cmHost splits "host:port".
func cmHost(endpoint string) string {
	if i := strings.LastIndexByte(endpoint, ':'); i > 0 {
		if _, err := strconv.Atoi(endpoint[i+1:]); err == nil {
			return endpoint[:i]
		}
	}
	return endpoint
}

// fetchCMAddrs returns every IPv4 address of Steam's CM servers (both
// websocket hostnames, resolved, and raw netfilter addresses). Any failure
// is an error: the blocker refuses to work without this safety list.
func fetchCMAddrs(ctx context.Context) (map[netip.Addr]string, error) {
	out := map[netip.Addr]string{}
	for _, u := range []string{cmListWebsocketsURL, cmListNetfilterURL} {
		b, _, err := httpGet(ctx, u, 1<<20)
		if err != nil {
			return nil, err
		}
		list, err := ParseCMList(b)
		if err != nil {
			return nil, err
		}
		hosts := map[string]bool{}
		for _, e := range list {
			hosts[cmHost(e.Endpoint)] = true
		}
		for h := range hosts {
			if a, err := netip.ParseAddr(h); err == nil {
				out[a.Unmap()] = h
				continue
			}
			addrs, err := sys.LookupIP(ctx, h)
			if err != nil {
				return nil, fmt.Errorf("resolve Steam CM %s: %w", h, err)
			}
			for _, a := range addrs {
				out[a.Unmap()] = h
			}
		}
	}
	return out, nil
}
