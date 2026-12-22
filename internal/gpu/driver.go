package gpu

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Zazzop/cs2opt/internal/cli"
	"github.com/Zazzop/cs2opt/internal/hw"
)

// Official pages shown when automatic lookup is impossible.
const (
	NVIDIADriverPage = "https://www.nvidia.com/en-us/drivers/"
	AMDDriverPage    = "https://www.amd.com/en/support/download/drivers.html"
	IntelDriverPage  = "https://www.intel.com/content/www/us/en/download-center/home.html"
)

// NVIDIA's (undocumented but long-lived) driver lookup endpoints, verified
// 2026-12-16: psid=120 pfid=933 osID=57/135 returned 621.47 (Dec 01 2026).
const (
	nvLookupURL = "https://www.nvidia.com/Download/API/lookupValueSearch.aspx?TypeID="
	nvDriverURL = "https://gfwsl.geforce.com/services_toolkit/services/com/nvidia/services/AjaxDriverService.php"
	osWin10x64  = 57
	osWin11     = 135
)

// HTTPGet fetches a URL (swapped in tests). It sends a generic user agent
// and never any user data.
var HTTPGet = func(ctx context.Context, u string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) cs2opt")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, req.URL.Host)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

type lookupXML struct {
	Values []struct {
		ParentID string `xml:"ParentID,attr"`
		Name     string `xml:"Name"`
		Value    string `xml:"Value"`
	} `xml:"LookupValues>LookupValue"`
}

// Product is one NVIDIA product with its series.
type Product struct {
	Name     string `json:"name"`
	PFID     int    `json:"pfid"`
	PSID     int    `json:"psid"`
	Series   string `json:"series"`
	Notebook bool   `json:"notebook"`
}

// ParseProducts combines TypeID=2 (series) and TypeID=3 (products) XML.
func ParseProducts(seriesXML, productsXML []byte) ([]Product, error) {
	var s, p lookupXML
	if err := xml.Unmarshal(seriesXML, &s); err != nil {
		return nil, fmt.Errorf("series list: %w", err)
	}
	if err := xml.Unmarshal(productsXML, &p); err != nil {
		return nil, fmt.Errorf("product list: %w", err)
	}
	series := map[string]string{}
	for _, v := range s.Values {
		series[strings.TrimSpace(v.Value)] = strings.TrimSpace(v.Name)
	}
	var out []Product
	for _, v := range p.Values {
		pf, err1 := strconv.Atoi(strings.TrimSpace(v.Value))
		ps, err2 := strconv.Atoi(strings.TrimSpace(v.ParentID))
		if err1 != nil || err2 != nil {
			continue
		}
		sn := series[strconv.Itoa(ps)]
		out = append(out, Product{Name: strings.TrimSpace(v.Name), PFID: pf, PSID: ps, Series: sn,
			Notebook: strings.Contains(strings.ToLower(sn), "notebook")})
	}
	if len(out) == 0 {
		return nil, errors.New("NVIDIA product list is empty")
	}
	return out, nil
}

// MatchProduct maps a GPU name ("NVIDIA GeForce RTX 3070") to a product.
// Names are compared with and without the "NVIDIA " prefix (RTX 40/50
// entries carry it, RTX 30 entries do not) and without "with Max-Q Design".
func MatchProduct(ps []Product, gpuName string, laptop bool) (Product, bool) {
	base := strings.TrimSpace(gpuName)
	base = strings.TrimSuffix(base, " with Max-Q Design")
	cands := []string{base, strings.TrimPrefix(base, "NVIDIA "), "NVIDIA " + strings.TrimPrefix(base, "NVIDIA ")}
	if laptop && !strings.Contains(strings.ToLower(base), "laptop") {
		nb := strings.TrimPrefix(base, "NVIDIA ") + " Laptop GPU"
		cands = append([]string{nb, "NVIDIA " + nb}, cands...)
	}
	var best Product
	found := false
	for _, cand := range cands {
		for _, p := range ps {
			if !strings.EqualFold(p.Name, cand) {
				continue
			}
			if !found || (p.Notebook == laptop && best.Notebook != laptop) {
				best, found = p, true
			}
		}
		if found {
			return best, true
		}
	}
	return Product{}, false
}

// LatestDriver is the parsed lookup result.
type LatestDriver struct {
	Version     string `json:"version"`
	Name        string `json:"name"`
	ReleaseDate string `json:"releaseDate"`
	DetailsURL  string `json:"detailsUrl"`
	DownloadURL string `json:"downloadUrl"`
	WHQL        bool   `json:"whql"`
}

// ParseDriverLookup parses AjaxDriverService JSON.
func ParseDriverLookup(b []byte) (LatestDriver, error) {
	var r struct {
		Success string `json:"Success"`
		IDS     []struct {
			DownloadInfo struct {
				Version, Name, ReleaseDateTime, DetailsURL, DownloadURL, IsWHQL string
			} `json:"downloadInfo"`
		} `json:"IDS"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return LatestDriver{}, fmt.Errorf("driver lookup response: %w", err)
	}
	if r.Success != "1" || len(r.IDS) == 0 || r.IDS[0].DownloadInfo.Version == "" {
		return LatestDriver{}, errors.New("driver lookup returned no result")
	}
	d := r.IDS[0].DownloadInfo
	name, _ := url.QueryUnescape(d.Name)
	return LatestDriver{Version: d.Version, Name: name, ReleaseDate: d.ReleaseDateTime, DetailsURL: d.DetailsURL,
		DownloadURL: d.DownloadURL, WHQL: d.IsWHQL == "1"}, nil
}

// CompareVersions compares dotted numeric versions (621.47 vs 610.12).
func CompareVersions(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// cachedFetch caches a download in Data\cache for maxAge.
func cachedFetch(c *cli.Ctx, name, u string, maxAge time.Duration) ([]byte, error) {
	dir := filepath.Join(c.Paths.Data, "cache")
	p := filepath.Join(dir, name)
	if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) < maxAge {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return b, nil
		}
	}
	b, err := HTTPGet(c, u)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err == nil {
		_ = os.WriteFile(p, b, 0o644)
	}
	return b, nil
}

// LookupNVIDIA finds the latest WHQL Game Ready driver for a GPU name.
func LookupNVIDIA(c *cli.Ctx, gpuName string, laptop, win11 bool) (Product, LatestDriver, error) {
	sx, err := cachedFetch(c, "nvidia-series.xml", nvLookupURL+"2", 7*24*time.Hour)
	if err != nil {
		return Product{}, LatestDriver{}, err
	}
	px, err := cachedFetch(c, "nvidia-products.xml", nvLookupURL+"3", 7*24*time.Hour)
	if err != nil {
		return Product{}, LatestDriver{}, err
	}
	ps, err := ParseProducts(sx, px)
	if err != nil {
		return Product{}, LatestDriver{}, err
	}
	p, ok := MatchProduct(ps, gpuName, laptop)
	if !ok {
		return Product{}, LatestDriver{}, fmt.Errorf("%q not found in NVIDIA's product list", gpuName)
	}
	osID := osWin10x64
	if win11 {
		osID = osWin11
	}
	q := url.Values{}
	for k, v := range map[string]string{"func": "DriverManualLookup", "psid": strconv.Itoa(p.PSID), "pfid": strconv.Itoa(p.PFID),
		"osID": strconv.Itoa(osID), "languageCode": "1033", "beta": "0", "isWHQL": "1", "dltype": "-1", "dch": "1",
		"upCRD": "0", "qnf": "0", "sort1": "0", "numberOfResults": "1"} {
		q.Set(k, v)
	}
	b, err := HTTPGet(c, nvDriverURL+"?"+q.Encode())
	if err != nil {
		return p, LatestDriver{}, err
	}
	d, err := ParseDriverLookup(b)
	return p, d, err
}

// nvidiaFixed lists the first version of each driver branch with every fix of
// NVIDIA's September 2026 security bulletin (5861, updated 2026-10-13):
// https://github.com/NVIDIA/product-security/blob/main/2026/5861/5861.md
// A branch covers everything up to the next one in this list.
var nvidiaFixed = []struct{ branch, fixed string }{
	{"615.00", "616.56"},
	{"610.00", "610.88"},
	{"580.00", "582.78"}, // Maxwell, Pascal and Volta stay on this branch
}

// NVIDIAPatched reports whether a driver has the fixes of that bulletin.
func NVIDIAPatched(version string) bool {
	for _, b := range nvidiaFixed {
		if CompareVersions(version, b.branch) >= 0 {
			// Between two branches (590 to 609) no fixed version is listed.
			return CompareVersions(version, b.fixed) >= 0 && (b.branch != "580.00" || CompareVersions(version, "590.00") < 0)
		}
	}
	return false
}

func olderDriverAdvice(installed string) string {
	if !NVIDIAPatched(installed) {
		return "A newer driver exists, and " + installed + " misses fixes from NVIDIA's September 2026 security bulletin (fixed in 616.56, 610.88 and 582.78): update."
	}
	return "A newer driver exists. It is no proven gain in CS2, and " + installed + " has the fixes of NVIDIA's September 2026 security bulletin: staying on a version that runs well for you is fine. If you update, compare with 'cs2opt benchmark'."
}

// DriverReport is the result of gpu driver.
type DriverReport struct {
	GPUs []DriverStatus `json:"gpus"`
}

// DriverStatus is installed vs latest for one GPU.
type DriverStatus struct {
	GPU       string        `json:"gpu"`
	Vendor    string        `json:"vendor"`
	Installed string        `json:"installed"`
	Windows   string        `json:"windowsDriverVersion"`
	Latest    *LatestDriver `json:"latest,omitempty"`
	Product   *Product      `json:"product,omitempty"`
	Status    string        `json:"status"` // current, outdated, newer, unknown
	// Advice says in words what an older version means (NVIDIA only).
	Advice string `json:"advice,omitempty"`
	Page   string `json:"page"`
	Error  string `json:"error,omitempty"`
}

func (r DriverReport) CSV() ([]string, [][]string) {
	var rows [][]string
	for _, g := range r.GPUs {
		latest := ""
		if g.Latest != nil {
			latest = g.Latest.Version
		}
		rows = append(rows, []string{g.GPU, g.Vendor, g.Installed, latest, g.Status, g.Page})
	}
	return []string{"gpu", "vendor", "installed", "latest", "status", "page"}, rows
}

// CheckDrivers builds the report (network access for NVIDIA only).
func CheckDrivers(c *cli.Ctx, in *hw.Info, online bool) DriverReport {
	var rep DriverReport
	for _, g := range in.GPUs {
		if g.Virtual {
			continue
		}
		st := DriverStatus{GPU: g.Name, Vendor: g.Vendor, Installed: g.VendorVersion, Windows: g.DriverVersion, Status: "unknown"}
		if st.Installed == "" {
			st.Installed = g.DriverVersion
		}
		switch g.Vendor {
		case hw.VendorNVIDIA:
			st.Page = NVIDIADriverPage
			if !online {
				st.Error = "online lookup skipped"
				break
			}
			p, d, err := LookupNVIDIA(c, g.Name, in.Laptop, in.OS.Windows11)
			if err != nil {
				st.Error = err.Error()
				break
			}
			st.Product, st.Latest = &p, &d
			if d.DetailsURL != "" {
				st.Page = d.DetailsURL
			}
			switch CompareVersions(st.Installed, d.Version) {
			case -1:
				st.Status, st.Advice = "outdated", olderDriverAdvice(st.Installed)
			case 0:
				st.Status = "current"
			default:
				st.Status = "newer"
			}
		case hw.VendorAMD:
			st.Page = AMDDriverPage
			st.Error = "AMD offers no public version API; the Windows driver version is not the Adrenalin version — compare on the official page"
		case hw.VendorIntel:
			st.Page = IntelDriverPage
			st.Error = "Intel offers no public version API — use the official page or Intel Driver & Support Assistant"
		}
		rep.GPUs = append(rep.GPUs, st)
	}
	return rep
}

func runDriver(c *cli.Ctx, args []string) error {
	fs := c.Flags("gpu driver", "Compares the installed driver with NVIDIA's latest WHQL Game Ready driver. Never downloads or installs anything.")
	offline := fs.Bool("offline", false, "do not contact NVIDIA; only show installed versions")
	if err := cli.Parse(fs, args, false); err != nil {
		return err
	}
	in, err := hw.Detect(c)
	if err != nil {
		return err
	}
	sp := c.UI.Spin("checking driver versions")
	rep := CheckDrivers(c, in, !*offline)
	sp.Stop()
	return c.Emit(rep, func() {
		u := c.UI
		u.Header("GPU drivers")
		var rows [][]string
		for _, g := range rep.GPUs {
			latest := "n/a"
			if g.Latest != nil {
				latest = g.Latest.Version + " (" + g.Latest.ReleaseDate + ")"
			}
			st := g.Status
			switch st {
			case "outdated":
				if st = "newer available"; !NVIDIAPatched(g.Installed) {
					st = u.Yellow("update (security)")
				}
			case "current":
				st = u.Green(st)
			}
			rows = append(rows, []string{g.GPU, g.Installed, latest, st})
		}
		u.Table([]string{"GPU", "INSTALLED", "LATEST WHQL", "STATUS"}, rows)
		for _, g := range rep.GPUs {
			if g.Error != "" {
				u.Info("%s: %s", g.GPU, g.Error)
			}
			if g.Advice != "" {
				u.Info("%s", g.Advice)
			}
			u.Info("%s: official page %s", g.GPU, g.Page)
		}
		u.Info("cs2opt never installs drivers. Use the official installer. NVIDIA: 'Custom › Clean installation' only if you have problems; it resets your driver settings and removes the retired NVIDIA Control Panel.")
	})
}
