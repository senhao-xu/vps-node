package web

import (
	"net"
	"strings"
)

// Region-keyed REALITY handshake-target candidate pools. Ported from
// CatEacc/vps-xray-runbook (MIT), which daily-probes these hosts for TLS 1.3 +
// h2 health. Sites were chosen to avoid free public CDNs (Cloudflare /
// CloudFront) and to look plausible as regional browsing targets; the agent
// probe re-validates every entry at run time because lists rot.
//
// The run types are updated per panel release; admins can override the pool
// per run via the `params.hosts` field of the sni detection run.

type sniCandidate struct {
	Host string
	Name string
}

var sniGlobalPool = []sniCandidate{
	{"www.kernel.org", "Linux 内核官网"},
	{"addons.mozilla.org", "Firefox 扩展商店"},
	{"www.python.org", "Python 官网"},
	{"www.openssl.org", "OpenSSL 官网"},
	{"www.debian.org", "Debian 官网"},
}

var sniRegionalPools = map[string][]sniCandidate{
	"US": {
		{"www.ebay.com", "eBay"},
		{"www.airbnb.com", "Airbnb"},
		{"www.ups.com", "UPS"},
		{"www.amd.com", "AMD"},
		{"www.harvard.edu", "哈佛大学"},
	},
	"CA": {
		{"www.utoronto.ca", "多伦多大学"},
		{"www.aircanada.com", "加拿大航空"},
		{"www.uwo.ca", "韦仕敦大学"},
	},
	"JP": {
		{"www.sony.jp", "索尼日本"},
		{"www.nintendo.co.jp", "任天堂日本"},
		{"www.uniqlo.com", "优衣库"},
		{"www.asics.com", "亚瑟士"},
		{"www.rakuten.co.jp", "日本乐天"},
	},
	"HK": {
		{"www.mandarinoriental.com", "文华东方酒店"},
		{"www.k11musea.com", "K11 MUSEA"},
		{"www.pacificplace.com.hk", "太古广场"},
		{"www.cathaypacific.com", "国泰航空"},
		{"www.cityu.edu.hk", "香港城市大学"},
	},
	"SG": {
		{"www.singaporeair.com", "新加坡航空"},
		{"www.marinabaysands.com", "滨海湾金沙"},
		{"www.visitsingapore.com", "新加坡旅游局"},
		{"www.capitaland.com", "凯德集团"},
		{"www.nus.edu.sg", "新加坡国立大学"},
	},
	"TW": {
		{"www.msi.com", "微星"},
		{"www.gigabyte.com", "技嘉"},
		{"www.evaair.com", "长荣航空"},
		{"www.acer.com", "宏碁"},
		{"www.benq.com", "明基"},
	},
	"KR": {
		{"www.naver.com", "Naver"},
		{"www.samsung.com", "三星"},
		{"www.koreanair.com", "大韩航空"},
		{"www.coupang.com", "Coupang"},
		{"www.lg.com", "LG"},
	},
	"GB": {
		{"www.virginatlantic.com", "维珍航空"},
		{"www.marksandspencer.com", "玛莎百货"},
		{"www.unilever.com", "联合利华"},
		{"www.arm.com", "Arm"},
		{"www.cam.ac.uk", "剑桥大学"},
	},
	"EU": {
		{"www.bosch.com", "博世"},
		{"www.adidas.com", "阿迪达斯"},
		{"www.bmw.com", "宝马"},
		{"www.mercedes-benz.com", "梅赛德斯奔驰"},
		{"www.sap.com", "SAP"},
	},
}

// euCountryCodes fold into the EU pool; anything not listed here and not a
// direct pool key falls back to the global pool.
var sniEUCountryCodes = map[string]bool{
	"DE": true, "NL": true, "FR": true, "CH": true, "AT": true, "SE": true,
	"FI": true, "PL": true, "IT": true, "ES": true, "LU": true, "IE": true,
	"NO": true, "DK": true, "BE": true, "CZ": true,
}

// sniCandidatesForCountry returns the regional + global candidate hosts for a
// detected server country (uppercase ISO code; "" / unknown → global pool).
func sniCandidatesForCountry(country string) []sniCandidate {
	regional := sniRegionalPools[country]
	if regional == nil && sniEUCountryCodes[country] {
		regional = sniRegionalPools["EU"]
	}
	hosts := make([]sniCandidate, 0, len(regional)+len(sniGlobalPool))
	hosts = append(hosts, regional...)
	return append(hosts, sniGlobalPool...)
}

// sniHostPattern guards custom and generated hosts: plain lowercase/uppercase
// domain names, no schemes, ports, wildcards, IPs or paths.
func isValidSNIHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			default:
				return false
			}
		}
		first, last := label[0], label[len(label)-1]
		if first == '-' || last == '-' {
			return false
		}
	}
	return true
}
