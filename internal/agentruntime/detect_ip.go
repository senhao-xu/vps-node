package agentruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"vps-node/internal/agentclient"
)

const (
	IPSourceNetCoffee   = "ip.net.coffee"
	IPSourceIPApiCom    = "ip-api.com"
	IPSourceIppure      = "ippure.com"
	IPSourceIP2Location = "ip2location.io"

	IPSourceDefault = IPSourceNetCoffee

	ipFetchTimeout  = 10 * time.Second
	ipResponseLimit = 1 << 20
)

const (
	defaultNetCoffeeTraceURL  = "https://ip.net.coffee/cdn-cgi/trace"
	defaultNetCoffeeLookupURL = "https://ip.net.coffee/api/ip/lookup/"
	defaultIPApiComURL        = "http://ip-api.com/json/?fields=status,message,countryCode,city,lat,lon,isp,as,mobile,proxy,hosting,query"
	defaultIppureURL          = "https://my.ippure.com/v1/info"
	defaultIP2LocationURL     = "https://api.ip2location.io/"
)

type IPDetector struct {
	tcp4  *http.Client
	plain *http.Client

	netCoffeeTraceURL  string
	netCoffeeLookupURL string
	ipApiURL           string
	ippureURL          string
	ip2locationURL     string
}

func NewIPDetector() *IPDetector {
	tcp4Transport := http.DefaultTransport.(*http.Transport).Clone()
	tcp4Transport.DialContext = dialTCP4
	return &IPDetector{
		tcp4: &http.Client{
			Timeout:   ipFetchTimeout,
			Transport: tcp4Transport,
		},
		plain:              &http.Client{Timeout: ipFetchTimeout},
		netCoffeeTraceURL:  defaultNetCoffeeTraceURL,
		netCoffeeLookupURL: defaultNetCoffeeLookupURL,
		ipApiURL:           defaultIPApiComURL,
		ippureURL:          defaultIppureURL,
		ip2locationURL:     defaultIP2LocationURL,
	}
}

func dialTCP4(ctx context.Context, _, addr string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
}

// formatASNNumber prefixes a numeric ASN with "AS"; a zero ASN (unknown) maps
// to an empty string instead of the degenerate "AS0".
func formatASNNumber(asn int) string {
	if asn == 0 {
		return ""
	}
	return fmt.Sprintf("AS%d", asn)
}

// formatASNString prefixes a textual ASN with "AS"; empty and "0" values map
// to an empty string instead of "AS"/"AS0".
func formatASNString(asn string) string {
	if asn == "" || asn == "0" {
		return ""
	}
	return "AS" + asn
}

func (d *IPDetector) Type() string { return detectionTypeIP }

func (d *IPDetector) Run(ctx context.Context, params json.RawMessage) ([]agentclient.DetectionItem, error) {
	source := IPSourceDefault
	if len(params) > 0 {
		var p struct {
			Source string `json:"source"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, fmt.Errorf("decode ip detection params: %w", err)
		}
		if s := strings.TrimSpace(p.Source); s != "" {
			source = s
		}
	}
	item, err := d.fetch(ctx, source)
	if err != nil {
		return nil, err
	}
	buf, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	return []agentclient.DetectionItem{buf}, nil
}

func (d *IPDetector) fetch(ctx context.Context, source string) (agentclient.IPResultItem, error) {
	switch source {
	case IPSourceNetCoffee:
		return d.fetchNetCoffee(ctx)
	case IPSourceIPApiCom:
		return d.fetchIPApiCom(ctx)
	case IPSourceIppure:
		return d.fetchIppure(ctx)
	case IPSourceIP2Location:
		return d.fetchIP2Location(ctx)
	default:
		return agentclient.IPResultItem{}, fmt.Errorf("unsupported ip source: %s", source)
	}
}

type netCoffeeGeo struct {
	Src string   `json:"src"`
	Lat *float64 `json:"lat"`
	Lon *float64 `json:"lon"`
}

type netCoffeeLookup struct {
	IP                    string         `json:"ip"`
	ASN                   int            `json:"asn"`
	ASOrganization        string         `json:"asOrganization"`
	CountryCode           string         `json:"countryCode"`
	City                  string         `json:"city"`
	RegisteredCountryCode string         `json:"registered_country_code"`
	GeoSources            []netCoffeeGeo `json:"geo_sources"`
	IsPublicService       bool           `json:"is_public_service"`
	IsDatacenter          bool           `json:"is_datacenter"`
	IsResidential         bool           `json:"isResidential"`
	IsMobile              bool           `json:"is_mobile"`
	IsVPN                 bool           `json:"is_vpn"`
	IsProxy               bool           `json:"is_proxy"`
	IsTor                 bool           `json:"is_tor"`
}

func (d *IPDetector) fetchNetCoffee(ctx context.Context) (agentclient.IPResultItem, error) {
	ip, err := d.netCoffeeTraceIP(ctx)
	if err != nil {
		return agentclient.IPResultItem{}, err
	}

	var result netCoffeeLookup
	if err := d.getJSON(ctx, d.plain, d.netCoffeeLookupURL+ip, &result); err != nil {
		return agentclient.IPResultItem{}, err
	}
	if result.IP == "" {
		return agentclient.IPResultItem{}, fmt.Errorf("ip.net.coffee lookup returned no ip")
	}

	ipType := ""
	switch {
	case result.IsTor || result.IsVPN || result.IsProxy:
		ipType = "proxy"
	case result.IsDatacenter:
		ipType = "hosting"
	case result.IsMobile:
		ipType = "mobile"
	case result.IsResidential:
		ipType = "isp"
	}

	native := ""
	if !result.IsPublicService && result.CountryCode != "" && result.RegisteredCountryCode != "" {
		native = "broadcast"
		if strings.EqualFold(result.CountryCode, result.RegisteredCountryCode) {
			native = "native"
		}
	}

	lat, lon := pickNetCoffeeGeo(result.GeoSources)
	return agentclient.IPResultItem{
		Source:    IPSourceNetCoffee,
		IPVersion: "v4",
		IP:        result.IP,
		ASN:       formatASNNumber(result.ASN),
		ASOrg:     result.ASOrganization,
		Country:   strings.ToUpper(result.CountryCode),
		City:      result.City,
		IPType:    ipType,
		Native:    native,
		Latitude:  lat,
		Longitude: lon,
	}, nil
}

func (d *IPDetector) netCoffeeTraceIP(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.netCoffeeTraceURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := d.tcp4.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ip.net.coffee trace returned status %d", resp.StatusCode)
	}

	ip := ""
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, ipResponseLimit))
	for scanner.Scan() {
		if value, ok := strings.CutPrefix(scanner.Text(), "ip="); ok {
			ip = strings.TrimSpace(value)
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if ip == "" {
		return "", fmt.Errorf("ip.net.coffee did not report the outbound ip")
	}
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("ip.net.coffee reported invalid ip %q", ip)
	}
	return ip, nil
}

func pickNetCoffeeGeo(sources []netCoffeeGeo) (float64, float64) {
	for _, name := range []string{"g3", "g2", "g7"} {
		for _, item := range sources {
			if item.Src == name && item.Lat != nil && item.Lon != nil {
				return *item.Lat, *item.Lon
			}
		}
	}
	return 0, 0
}

type ipApiComResponse struct {
	Status      string  `json:"status"`
	CountryCode string  `json:"countryCode"`
	City        string  `json:"city"`
	ISP         string  `json:"isp"`
	AS          string  `json:"as"`
	Mobile      bool    `json:"mobile"`
	Proxy       bool    `json:"proxy"`
	Hosting     bool    `json:"hosting"`
	Query       string  `json:"query"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
}

func (d *IPDetector) fetchIPApiCom(ctx context.Context) (agentclient.IPResultItem, error) {
	var result ipApiComResponse
	if err := d.getJSON(ctx, d.tcp4, d.ipApiURL, &result); err != nil {
		return agentclient.IPResultItem{}, err
	}
	if result.Status != "success" {
		return agentclient.IPResultItem{}, fmt.Errorf("ip-api.com query failed")
	}
	if strings.TrimSpace(result.Query) == "" {
		return agentclient.IPResultItem{}, fmt.Errorf("ip-api.com returned no ip")
	}

	ipType := "isp"
	if result.Hosting {
		ipType = "hosting"
	} else if result.Mobile {
		ipType = "mobile"
	} else if result.Proxy {
		ipType = "proxy"
	}

	return agentclient.IPResultItem{
		Source:    IPSourceIPApiCom,
		IPVersion: "v4",
		IP:        result.Query,
		ASN:       result.AS,
		ASOrg:     result.ISP,
		Country:   strings.ToUpper(result.CountryCode),
		City:      result.City,
		IPType:    ipType,
		Latitude:  result.Lat,
		Longitude: result.Lon,
	}, nil
}

type ippureResponse struct {
	IP             string `json:"ip"`
	ASN            int    `json:"asn"`
	AsOrganization string `json:"asOrganization"`
	CountryCode    string `json:"countryCode"`
	City           string `json:"city"`
	IsResidential  bool   `json:"isResidential"`
	IsBroadcast    *bool  `json:"isBroadcast"`
	Latitude       string `json:"latitude"`
	Longitude      string `json:"longitude"`
}

func (d *IPDetector) fetchIppure(ctx context.Context) (agentclient.IPResultItem, error) {
	var result ippureResponse
	if err := d.getJSON(ctx, d.tcp4, d.ippureURL, &result); err != nil {
		return agentclient.IPResultItem{}, err
	}
	if strings.TrimSpace(result.IP) == "" {
		return agentclient.IPResultItem{}, fmt.Errorf("ippure.com returned no ip")
	}

	ipType := "hosting"
	if result.IsResidential {
		ipType = "isp"
	}

	native := ""
	if result.IsBroadcast != nil {
		native = "native"
		if *result.IsBroadcast {
			native = "broadcast"
		}
	}

	lat, _ := strconv.ParseFloat(result.Latitude, 64)
	lon, _ := strconv.ParseFloat(result.Longitude, 64)
	return agentclient.IPResultItem{
		Source:    IPSourceIppure,
		IPVersion: "v4",
		IP:        result.IP,
		ASN:       formatASNNumber(result.ASN),
		ASOrg:     result.AsOrganization,
		Country:   strings.ToUpper(result.CountryCode),
		City:      result.City,
		IPType:    ipType,
		Native:    native,
		Latitude:  lat,
		Longitude: lon,
	}, nil
}

type ip2LocationResponse struct {
	IP          string  `json:"ip"`
	CountryCode string  `json:"country_code"`
	CityName    string  `json:"city_name"`
	ASN         string  `json:"asn"`
	As          string  `json:"as"`
	IsProxy     bool    `json:"is_proxy"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
}

func (d *IPDetector) fetchIP2Location(ctx context.Context) (agentclient.IPResultItem, error) {
	var result ip2LocationResponse
	if err := d.getJSON(ctx, d.tcp4, d.ip2locationURL, &result); err != nil {
		return agentclient.IPResultItem{}, err
	}
	if strings.TrimSpace(result.IP) == "" {
		return agentclient.IPResultItem{}, fmt.Errorf("ip2location.io returned no ip")
	}

	ipType := ""
	if result.IsProxy {
		ipType = "proxy"
	}

	return agentclient.IPResultItem{
		Source:    IPSourceIP2Location,
		IPVersion: "v4",
		IP:        result.IP,
		ASN:       formatASNString(result.ASN),
		ASOrg:     result.As,
		Country:   strings.ToUpper(result.CountryCode),
		City:      result.CityName,
		IPType:    ipType,
		Latitude:  result.Latitude,
		Longitude: result.Longitude,
	}, nil
}

func (d *IPDetector) getJSON(ctx context.Context, client *http.Client, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ip source %s returned status %d", url, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, ipResponseLimit)).Decode(out)
}
