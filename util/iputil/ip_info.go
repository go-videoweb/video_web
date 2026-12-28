package iputil

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"time"
)

const (
	searchAPI     = "http://ip-api.com/json/"
	searchSuffix  = "?lang=zh-CN"
	lookupTimeout = 500 * time.Millisecond
)

// These special-use ranges can pass netip's global-unicast check.
var specialUsePrefixes = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var ipv6GlobalUnicast = netip.MustParsePrefix("2000::/3")

// IPInfo contains information about an IP address.
type IPInfo struct {
	Query     string `json:"query"`     //待查询的IP
	Status    string `json:"status"`    //查询状态，如success
	Continent string `json:"continent"` //大洲	//Mobile  bool `json:"mobile"`
	Country   string `json:"country"`
	City      string `json:"city"`
	//Proxy   bool `json:"proxy"`
	//Hosting bool `json:"hosting"`
	//Lat           float64 `json:"lat"`       //纬度
	//Lon           float64 `json:"lon"`       //经度
	//ContinentCode string  `json:"continentCode"`
	//CountryCode   string  `json:"countryCode"`
	//Region        string  `json:"region"`
	//RegionName    string  `json:"regionName"`
	//District      string  `json:"district"`
	//Zip           string  `json:"zip"`
	//Timezone      string  `json:"timezone"`
	//Offset        string  `json:"offset"`
	//Currency      string  `json:"currency"`
	//ISP           string  `json:"ISP"`
	//Org           string  `json:"org"`
	//As            string  `json:"as"`
	//AsName        string  `json:"asName"`
}

// GetIPInfo looks up a public IP address within a fraction of the caller's budget.
func GetIPInfo(ctx context.Context, ip string) (*IPInfo, error) {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return nil, err
	}
	addr = addr.Unmap()
	if !isPublicLookupAddress(addr) {
		return nil, fmt.Errorf("IP address is not eligible for public geolocation")
	}

	timeout := lookupTimeout
	if deadline, ok := ctx.Deadline(); ok {
		// Leave time for the caller to finish its work after the lookup.
		timeout = min(timeout, time.Until(deadline)/2)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(lookupCtx, http.MethodGet, searchAPI+addr.String()+searchSuffix, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("IP geolocation returned HTTP %d", resp.StatusCode)
	}

	var ipInfo IPInfo
	if err := json.NewDecoder(resp.Body).Decode(&ipInfo); err != nil {
		return nil, err
	}
	if ipInfo.Status != "success" {
		return nil, fmt.Errorf("IP geolocation lookup failed")
	}

	return &ipInfo, nil
}

func isPublicLookupAddress(addr netip.Addr) bool {
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.Zone() != "" {
		return false
	}
	if addr.Is6() && !ipv6GlobalUnicast.Contains(addr) {
		return false
	}
	for _, prefix := range specialUsePrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// GetCountryAndCity returns the city and continent of an IP address.
func GetCountryAndCity(ctx context.Context, ip string) (string, string, error) {
	info, err := GetIPInfo(ctx, ip)
	if err != nil {
		return "", "", err
	}
	return info.City, info.Continent, nil
}
