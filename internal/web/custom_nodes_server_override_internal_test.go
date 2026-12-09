package web

import "testing"

func repeatedLabel(r byte, n int) string {
	out := make([]byte, n)
	for i := range out {
		out[i] = r
	}
	return string(out)
}

func TestNormalizeAndValidateEntryServerOverride(t *testing.T) {
	label63 := repeatedLabel('a', 63)
	label64 := repeatedLabel('a', 64)
	host253 := label63 + "." + label63 + "." + label63 + "." + repeatedLabel('b', 61) // 63*3 + 61 + 3 dots = 253 chars, the longest valid presentation-format name
	host254 := label63 + "." + label63 + "." + label63 + "." + repeatedLabel('b', 62) // one past the limit

	valid := map[string]string{
		// Bare IPs (IPv4 + IPv6) pass through normalized.
		"1.2.3.4":          "1.2.3.4",
		" 198.51.100.25 ":  "198.51.100.25",
		"2001:db8::1":      "2001:db8::1",
		"[2001:db8::42]":   "2001:db8::42",
		"[::1]":            "::1",
		"[::ffff:1.2.3.4]": "1.2.3.4", // IPv4-mapped normalizes to IPv4
		// Strict DNS hostnames.
		"example.com":            "example.com",
		"EXAMPLE.COM":            "EXAMPLE.COM",
		"localhost":              "localhost",
		"a-b.example.com":        "a-b.example.com",
		"0.example.com":          "0.example.com",
		"xn--nxasmq6b.example":   "xn--nxasmq6b.example",
		label63 + ".example.com": label63 + ".example.com",
		host253:                  host253,
		// Empty after trimming means "no override".
		"":    "",
		"   ": "",
	}
	for raw, want := range valid {
		got, err := normalizeAndValidateEntryServerOverride(raw)
		if err != nil {
			t.Fatalf("expected %q to be accepted, got error %v", raw, err)
		}
		if got != want {
			t.Fatalf("normalize %q = %q, want %q", raw, got, want)
		}
	}

	invalid := []string{
		// Scheme, port, path, query, fragment, userinfo.
		"https://1.2.3.4",
		"1.2.3.4:443",
		"example.com:80",
		"example.com/path",
		"example.com?q=1",
		"example.com#frag",
		"user@example.com",
		// Whitespace and control characters (incl. Unicode spaces).
		"bad host",
		"example\u00a0.com",
		"example\u2003.com",
		"example\t.com",
		"example\n.com",
		"exam\x01ple.com",
		"exam\x7fple.com",
		// Brackets that do not wrap exactly the whole value.
		"[example.com]",
		"[2001:db8::1]:443",
		"[2001:db8::1",
		"2001:db8::1]",
		"exa[mple.com",
		// Zone identifiers and percent escapes.
		"fe80::1%eth0",
		"[fe80::1%25eth0]",
		"example%20.com",
		// Quotes and angle brackets.
		`example"com`,
		"example<.com",
		"example>.com",
		// Hostname syntax violations.
		"-lead.example.com",
		"trail-.example.com",
		"hy-phen-.example.com",
		"example_.com",
		"double..dot.com",
		"example.com.",
		".example.com",
		label64 + ".example.com",
		host254,
	}
	for _, raw := range invalid {
		if _, err := normalizeAndValidateEntryServerOverride(raw); err == nil {
			t.Fatalf("expected %q to be rejected", raw)
		}
	}
}
