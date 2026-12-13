package agentruntime

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"vps-node/internal/agentclient"
)

func runIPDetector(t *testing.T, d *IPDetector, params json.RawMessage) []agentclient.IPResultItem {
	t.Helper()
	raw, err := d.Run(context.Background(), params)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	return decodeIPItems(t, raw)
}

func stubServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func traceStub(t *testing.T, ip string) *httptest.Server {
	t.Helper()
	return stubServer(t, http.StatusOK, "fl=1\nip="+ip+"\n")
}

func testIPDetector(traceURL, lookupURL, ipapiURL, ippureURL, ip2locURL string) *IPDetector {
	d := NewIPDetector()
	d.netCoffeeTraceURL = traceURL
	d.netCoffeeLookupURL = lookupURL
	d.ipApiURL = ipapiURL
	d.ippureURL = ippureURL
	d.ip2locationURL = ip2locURL
	return d
}

func TestNetCoffeeNormalization(t *testing.T) {
	var lookupPath string
	trace := stubServer(t, http.StatusOK, "fl=1\nip=203.0.113.7\nts=123\n")
	lookup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lookupPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"ip": "203.0.113.7", "asn": 4837, "asOrganization": "CHINA UNICOM",
			"countryCode": "cn", "city": "Shanghai", "registered_country_code": "CN",
			"is_public_service": false, "is_datacenter": false, "isResidential": true,
			"is_mobile": false, "is_vpn": false, "is_proxy": false, "is_tor": false,
			"geo_sources": [
				{"src": "g2", "lat": 31.2, "lon": 121.4},
				{"src": "g3", "lat": 31.23, "lon": 121.47},
				{"src": "g7", "lat": 31.0, "lon": 121.0}
			]
		}`))
	}))
	t.Cleanup(lookup.Close)

	d := testIPDetector(trace.URL, lookup.URL+"/lookup/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	items := runIPDetector(t, d, nil)
	if len(items) != 1 {
		t.Fatalf("expected a single item, got %d", len(items))
	}
	item := items[0]
	if item.Source != IPSourceNetCoffee || item.IPVersion != "v4" || item.IP != "203.0.113.7" {
		t.Fatalf("unexpected identity fields: %+v", item)
	}
	if item.ASN != "AS4837" || item.ASOrg != "CHINA UNICOM" {
		t.Fatalf("unexpected asn/org: %+v", item)
	}
	if item.Country != "CN" || item.City != "Shanghai" {
		t.Fatalf("country must be uppercased: %+v", item)
	}
	if item.IPType != "isp" {
		t.Fatalf("residential without proxy flags must map to isp, got %q", item.IPType)
	}
	if item.Native != "native" {
		t.Fatalf("matching country codes must map to native, got %q", item.Native)
	}
	if item.Latitude != 31.23 || item.Longitude != 121.47 {
		t.Fatalf("g3 must win the geo pick, got %v/%v", item.Latitude, item.Longitude)
	}
	if lookupPath != "/lookup/203.0.113.7" {
		t.Fatalf("lookup must query the traced ip, got %q", lookupPath)
	}
}

func TestNetCoffeeTypePriorityGeoFallbackAndBroadcast(t *testing.T) {
	lookup := stubServer(t, http.StatusOK, `{
		"ip": "198.51.100.1", "asn": 64512, "asOrganization": "Relay",
		"countryCode": "US", "city": "LA", "registered_country_code": "cn",
		"is_public_service": false, "is_tor": true, "is_vpn": false, "is_proxy": false,
		"geo_sources": [
			{"src": "g3", "lat": null, "lon": null},
			{"src": "g7", "lat": 1.5, "lon": 2.5}
		]
	}`)
	t.Cleanup(lookup.Close)
	d := testIPDetector(traceStub(t, "198.51.100.1").URL, lookup.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	items := runIPDetector(t, d, nil)
	item := items[0]
	if item.IPType != "proxy" {
		t.Fatalf("tor must win the type priority, got %q", item.IPType)
	}
	if item.Native != "broadcast" {
		t.Fatalf("mismatched registered country must be broadcast, got %q", item.Native)
	}
	if item.Latitude != 1.5 || item.Longitude != 2.5 {
		t.Fatalf("geo pick must skip sources without coordinates and fall back to g7, got %v/%v", item.Latitude, item.Longitude)
	}
}

func TestNetCoffeePublicServiceSkipsNativeness(t *testing.T) {
	lookup := stubServer(t, http.StatusOK, `{
		"ip": "198.51.100.2", "asn": 13335, "asOrganization": "CF",
		"countryCode": "US", "city": "PHX", "registered_country_code": "CN",
		"is_public_service": true, "is_datacenter": true
	}`)
	d := testIPDetector(traceStub(t, "198.51.100.2").URL, lookup.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	items := runIPDetector(t, d, nil)
	item := items[0]
	if item.IPType != "hosting" {
		t.Fatalf("datacenter must map to hosting, got %q", item.IPType)
	}
	if item.Native != "" {
		t.Fatalf("public service ips must not get a nativeness verdict, got %q", item.Native)
	}
	if item.Latitude != 0 || item.Longitude != 0 {
		t.Fatalf("missing geo_sources must yield zeros, got %v/%v", item.Latitude, item.Longitude)
	}
}

func TestNetCoffeeFailurePaths(t *testing.T) {
	ctx := context.Background()

	traceNoIP := stubServer(t, http.StatusOK, "fl=1\nts=123\n")
	lookup := stubServer(t, http.StatusOK, `{"ip": "203.0.113.9"}`)
	d := testIPDetector(traceNoIP.URL, lookup.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	if _, err := d.Run(ctx, nil); err == nil || !strings.Contains(err.Error(), "did not report the outbound ip") {
		t.Fatalf("trace without ip= must fail, got %v", err)
	}

	traceBad := stubServer(t, http.StatusInternalServerError, "boom")
	d = testIPDetector(traceBad.URL, lookup.URL, "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	if _, err := d.Run(ctx, nil); err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("failing trace must surface the status, got %v", err)
	}

	traceOK := stubServer(t, http.StatusOK, "ip=203.0.113.9\n")
	lookupBad := stubServer(t, http.StatusInternalServerError, `{"error":"x"}`)
	d = testIPDetector(traceOK.URL, lookupBad.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	if _, err := d.Run(ctx, nil); err == nil || !strings.Contains(err.Error(), "status 500") {
		t.Fatalf("failing lookup must surface the status, got %v", err)
	}

	lookupEmpty := stubServer(t, http.StatusOK, `{}`)
	d = testIPDetector(traceOK.URL, lookupEmpty.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	if _, err := d.Run(ctx, nil); err == nil {
		t.Fatal("lookup without ip must fail")
	}

	traceInvalidIP := stubServer(t, http.StatusOK, "ip=../../etc/passwd\n")
	d = testIPDetector(traceInvalidIP.URL, lookup.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	if _, err := d.Run(ctx, nil); err == nil || !strings.Contains(err.Error(), "invalid ip") {
		t.Fatalf("trace returning non-IP must fail validation, got %v", err)
	}
}

func TestIPApiComNormalization(t *testing.T) {
	srv := stubServer(t, http.StatusOK, `{
		"status": "success", "countryCode": "us", "city": "Dallas",
		"isp": "Tier.Net", "as": "AS40021 route", "mobile": true, "proxy": true, "hosting": true,
		"query": "198.51.100.3", "lat": 32.7, "lon": -96.8
	}`)
	d := testIPDetector("http://unused.invalid/trace", "https://unused.invalid/lookup", srv.URL, "https://unused.invalid/y", "https://unused.invalid/z")
	items := runIPDetector(t, d, json.RawMessage(`{"source":"ip-api.com"}`))
	item := items[0]
	if item.Source != IPSourceIPApiCom || item.IP != "198.51.100.3" || item.IPVersion != "v4" {
		t.Fatalf("unexpected identity fields: %+v", item)
	}
	if item.IPType != "hosting" {
		t.Fatalf("hosting must win over mobile/proxy, got %q", item.IPType)
	}
	if item.ASN != "AS40021 route" || item.ASOrg != "Tier.Net" {
		t.Fatalf("as goes to asn and isp to as_org: %+v", item)
	}
	if item.Country != "US" || item.City != "Dallas" {
		t.Fatalf("unexpected geo fields: %+v", item)
	}
	if item.Native != "" {
		t.Fatalf("ip-api.com must not judge nativeness, got %q", item.Native)
	}
	if item.Latitude != 32.7 || item.Longitude != -96.8 {
		t.Fatalf("unexpected coordinates: %+v", item)
	}
}

func TestIPApiComMobileProxyFallbackAndFailure(t *testing.T) {
	mobile := stubServer(t, http.StatusOK, `{"status":"success","countryCode":"JP","city":"Tokyo","isp":"Docomo","as":"AS17714","mobile":true,"proxy":false,"hosting":false,"query":"198.51.100.4","lat":35.6,"lon":139.7}`)
	d := testIPDetector("", "", mobile.URL, "", "")
	items := runIPDetector(t, d, json.RawMessage(`{"source":"ip-api.com"}`))
	if items[0].IPType != "mobile" {
		t.Fatalf("mobile without hosting must be mobile, got %q", items[0].IPType)
	}

	proxy := stubServer(t, http.StatusOK, `{"status":"success","countryCode":"SG","city":"","isp":"VPS","as":"AS0","mobile":false,"proxy":true,"hosting":false,"query":"198.51.100.5"}`)
	d = testIPDetector("", "", proxy.URL, "", "")
	items = runIPDetector(t, d, json.RawMessage(`{"source":"ip-api.com"}`))
	if items[0].IPType != "proxy" {
		t.Fatalf("proxy without hosting/mobile must be proxy, got %q", items[0].IPType)
	}

	failed := stubServer(t, http.StatusOK, `{"status":"fail","message":"reserved"}`)
	d = testIPDetector("", "", failed.URL, "", "")
	if _, err := d.Run(context.Background(), json.RawMessage(`{"source":"ip-api.com"}`)); err == nil {
		t.Fatal("failed query must return an error")
	}
}

func TestIppureNormalization(t *testing.T) {
	srv := stubServer(t, http.StatusOK, `{
		"ip": "203.0.113.10", "asn": 9009, "asOrganization": "M247",
		"country": "Netherlands", "countryCode": "nl", "city": "Amsterdam",
		"fraudScore": 12, "isResidential": false, "isBroadcast": null,
		"latitude": "52.37", "longitude": "4.89"
	}`)
	d := testIPDetector("", "", "", srv.URL, "")
	items := runIPDetector(t, d, json.RawMessage(`{"source":"ippure.com"}`))
	item := items[0]
	if item.Source != IPSourceIppure || item.IP != "203.0.113.10" {
		t.Fatalf("unexpected identity fields: %+v", item)
	}
	if item.IPType != "hosting" {
		t.Fatalf("non-residential must be hosting, got %q", item.IPType)
	}
	if item.Native != "" {
		t.Fatalf("nil isBroadcast must stay empty, got %q", item.Native)
	}
	if item.ASN != "AS9009" || item.Country != "NL" || item.City != "Amsterdam" {
		t.Fatalf("unexpected asn/country: %+v", item)
	}
	if item.Latitude != 52.37 || item.Longitude != 4.89 {
		t.Fatalf("string coordinates must parse: %v/%v", item.Latitude, item.Longitude)
	}
}

func TestIppureBroadcastAndResidential(t *testing.T) {
	srv := stubServer(t, http.StatusOK, `{
		"ip": "203.0.113.11", "asn": 4134, "asOrganization": "Chinanet",
		"countryCode": "cn", "city": "Guangzhou", "isResidential": true,
		"isBroadcast": true, "latitude": "23.1", "longitude": "bad"
	}`)
	d := testIPDetector("", "", "", srv.URL, "")
	items := runIPDetector(t, d, json.RawMessage(`{"source":"ippure.com"}`))
	item := items[0]
	if item.IPType != "isp" {
		t.Fatalf("residential must be isp, got %q", item.IPType)
	}
	if item.Native != "broadcast" {
		t.Fatalf("isBroadcast=true must be broadcast, got %q", item.Native)
	}
	if item.Country != "CN" {
		t.Fatalf("country must be uppercased, got %q", item.Country)
	}
	if item.Longitude != 0 || item.Latitude != 23.1 {
		t.Fatalf("unparseable coordinate must stay zero, got %v/%v", item.Latitude, item.Longitude)
	}

	nativeSrv := stubServer(t, http.StatusOK, `{"ip":"203.0.113.12","asn":1,"asOrganization":"X","countryCode":"DE","city":"Berlin","isResidential":false,"isBroadcast":false,"latitude":"0","longitude":"0"}`)
	d = testIPDetector("", "", "", nativeSrv.URL, "")
	items = runIPDetector(t, d, json.RawMessage(`{"source":"ippure.com"}`))
	if items[0].Native != "native" {
		t.Fatalf("isBroadcast=false must be native, got %q", items[0].Native)
	}
}

func TestIP2LocationNormalization(t *testing.T) {
	srv := stubServer(t, http.StatusOK, `{
		"ip": "203.0.113.13", "country_code": "hk", "city_name": "Hong Kong",
		"asn": "4760", "as": "HKT", "is_proxy": true, "latitude": 22.3, "longitude": 114.2
	}`)
	d := testIPDetector("", "", "", "", srv.URL)
	items := runIPDetector(t, d, json.RawMessage(`{"source":"ip2location.io"}`))
	item := items[0]
	if item.Source != IPSourceIP2Location || item.IP != "203.0.113.13" || item.IPVersion != "v4" {
		t.Fatalf("unexpected identity fields: %+v", item)
	}
	if item.IPType != "proxy" {
		t.Fatalf("is_proxy must map to proxy, got %q", item.IPType)
	}
	if item.ASN != "AS4760" || item.ASOrg != "HKT" {
		t.Fatalf("string asn must get the AS prefix: %+v", item)
	}
	if item.Country != "HK" || item.City != "Hong Kong" {
		t.Fatalf("unexpected geo fields: %+v", item)
	}
	if item.Native != "" {
		t.Fatalf("ip2location.io must not judge nativeness, got %q", item.Native)
	}

	plain := stubServer(t, http.StatusOK, `{"ip":"203.0.113.14","country_code":"SG","city_name":"SG","asn":"0","as":"","is_proxy":false,"latitude":1.3,"longitude":103.8}`)
	d = testIPDetector("", "", "", "", plain.URL)
	items = runIPDetector(t, d, json.RawMessage(`{"source":"ip2location.io"}`))
	if items[0].IPType != "" {
		t.Fatalf("non-proxy must leave the type empty, got %q", items[0].IPType)
	}
	if items[0].ASN != "" {
		t.Fatalf("degenerate asn 0 must not render AS0, got %q", items[0].ASN)
	}
}

func TestASNDegenerateValuesOmitted(t *testing.T) {
	trace := traceStub(t, "203.0.113.30")
	lookup := stubServer(t, http.StatusOK, `{"ip":"203.0.113.30","asn":0,"asOrganization":"Unknown","countryCode":"US","city":"NYC","registered_country_code":"US"}`)
	d := testIPDetector(trace.URL, lookup.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	items := runIPDetector(t, d, nil)
	if items[0].ASN != "" {
		t.Fatalf("net.coffee asn 0 must render an empty asn, got %q", items[0].ASN)
	}

	ippure := stubServer(t, http.StatusOK, `{"ip":"203.0.113.31","asn":0,"asOrganization":"Unknown","countryCode":"us","city":"NYC","isResidential":false,"latitude":"1","longitude":"2"}`)
	d = testIPDetector("", "", "", ippure.URL, "")
	items = runIPDetector(t, d, json.RawMessage(`{"source":"ippure.com"}`))
	if items[0].ASN != "" {
		t.Fatalf("ippure asn 0 must render an empty asn, got %q", items[0].ASN)
	}

	ip2loc := stubServer(t, http.StatusOK, `{"ip":"203.0.113.32","country_code":"SG","city_name":"SG","asn":"","as":"HKT","is_proxy":false,"latitude":1.3,"longitude":103.8}`)
	d = testIPDetector("", "", "", "", ip2loc.URL)
	items = runIPDetector(t, d, json.RawMessage(`{"source":"ip2location.io"}`))
	if items[0].ASN != "" {
		t.Fatalf("ip2location empty asn must render an empty asn, got %q", items[0].ASN)
	}

	// The ip-api.com path keeps its raw "as" string untouched.
	ipapi := stubServer(t, http.StatusOK, `{"status":"success","countryCode":"US","city":"Dallas","isp":"Tier.Net","as":"40021","mobile":false,"proxy":false,"hosting":false,"query":"198.51.100.6","lat":1,"lon":2}`)
	d = testIPDetector("", "", ipapi.URL, "", "")
	items = runIPDetector(t, d, json.RawMessage(`{"source":"ip-api.com"}`))
	if items[0].ASN != "40021" {
		t.Fatalf("ip-api asn must pass through verbatim, got %q", items[0].ASN)
	}
}

func TestIPDetectorSourceSelection(t *testing.T) {
	var traceHits atomic.Int32
	trace := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceHits.Add(1)
		_, _ = w.Write([]byte("ip=203.0.113.20\n"))
	}))
	t.Cleanup(trace.Close)
	lookup := stubServer(t, http.StatusOK, `{"ip":"203.0.113.20"}`)
	d := testIPDetector(trace.URL, lookup.URL+"/", "http://unused.invalid/x", "https://unused.invalid/y", "https://unused.invalid/z")
	ctx := context.Background()

	items := runIPDetector(t, d, json.RawMessage(`{}`))
	if items[0].Source != IPSourceNetCoffee || traceHits.Load() != 1 {
		t.Fatalf("default source must be ip.net.coffee, got %+v hits=%d", items[0], traceHits.Load())
	}

	if _, err := d.Run(ctx, json.RawMessage(`{"source":"  "}`)); err != nil {
		t.Fatalf("blank source must fall back to the default: %v", err)
	}
	if traceHits.Load() != 2 {
		t.Fatalf("blank source must hit the default source, hits=%d", traceHits.Load())
	}

	if _, err := d.Run(ctx, json.RawMessage(`{"source":"example.dev"}`)); err == nil || !strings.Contains(err.Error(), "unsupported ip source") {
		t.Fatalf("unsupported source must fail, got %v", err)
	}
	if _, err := d.Run(ctx, json.RawMessage(`not-json`)); err == nil {
		t.Fatal("malformed params must fail")
	}
}

func TestDialTCP4ForcesIPv4(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	conn, err := dialTCP4(context.Background(), "tcp", host)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	local, ok := conn.LocalAddr().(*net.TCPAddr)
	if !ok || local.IP.To4() == nil {
		t.Fatalf("tcp4 dialer must produce an IPv4 local address, got %v", conn.LocalAddr())
	}
	remote, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || remote.IP.To4() == nil {
		t.Fatalf("tcp4 dialer must produce an IPv4 remote address, got %v", conn.RemoteAddr())
	}
}

func TestIPDetectorImplementsDetector(t *testing.T) {
	var d Detector = NewIPDetector()
	if d.Type() != "ip" {
		t.Fatalf("detector type = %q, want ip", d.Type())
	}
}

type failingRoundTripper struct{}

func (failingRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, net.ErrClosed
}

func TestIPDetectorUsesTCP4AndRejectsEmptyIPs(t *testing.T) {
	ctx := context.Background()

	// Empty IP responses from ippure / ip2location / ip-api must fail.
	emptyIppure := stubServer(t, http.StatusOK, `{"asn":1,"countryCode":"US"}`)
	d := testIPDetector("", "", "", emptyIppure.URL, "")
	if _, err := d.Run(ctx, json.RawMessage(`{"source":"ippure.com"}`)); err == nil {
		t.Fatal("ippure without ip must error")
	}

	emptyIP2Loc := stubServer(t, http.StatusOK, `{"country_code":"US"}`)
	d = testIPDetector("", "", "", "", emptyIP2Loc.URL)
	if _, err := d.Run(ctx, json.RawMessage(`{"source":"ip2location.io"}`)); err == nil {
		t.Fatal("ip2location without ip must error")
	}

	emptyIPApi := stubServer(t, http.StatusOK, `{"status":"success","countryCode":"US"}`)
	d = testIPDetector("", "", emptyIPApi.URL, "", "")
	if _, err := d.Run(ctx, json.RawMessage(`{"source":"ip-api.com"}`)); err == nil {
		t.Fatal("ip-api without query ip must error")
	}

	// Sabotage d.plain so ip-api.com, ippure.com, and ip2location.io prove they
	// all use the IPv4-pinned d.tcp4 client.
	ipapi := stubServer(t, http.StatusOK, `{"status":"success","countryCode":"US","query":"198.51.100.1"}`)
	ippure := stubServer(t, http.StatusOK, `{"ip":"198.51.100.2","countryCode":"US"}`)
	ip2loc := stubServer(t, http.StatusOK, `{"ip":"198.51.100.3","country_code":"US"}`)
	d = testIPDetector("", "", ipapi.URL, ippure.URL, ip2loc.URL)
	d.plain = &http.Client{Transport: failingRoundTripper{}}

	for _, src := range []string{IPSourceIPApiCom, IPSourceIppure, IPSourceIP2Location} {
		items := runIPDetector(t, d, json.RawMessage(`{"source":"`+src+`"}`))
		if len(items) != 1 || items[0].IP == "" {
			t.Fatalf("source %s must use tcp4 client, got %+v", src, items)
		}
	}
}
