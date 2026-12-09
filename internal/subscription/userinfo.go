package subscription

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Userinfo represents parsed traffic and expiry metadata from an upstream
// Subscription-Userinfo HTTP response header.
type Userinfo struct {
	Upload   int64
	Download int64
	Total    int64
	Expire   *int64
}

// ParseUserinfo parses a Subscription-Userinfo header value (e.g.
// "upload=1024; download=2048; total=10737418240; expire=1798761600").
// Keys are matched case-insensitively; unknown or invalid fields are ignored.
// ok is false when no recognized valid numeric field is present.
func ParseUserinfo(raw string) (*Userinfo, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	var out Userinfo
	matched := false
	for _, part := range strings.Split(trimmed, ";") {
		key, val, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		n, ok := parseNonNegativeInt64(val)
		if !ok {
			continue
		}
		switch key {
		case "upload":
			out.Upload = n
			matched = true
		case "download":
			out.Download = n
			matched = true
		case "total":
			out.Total = n
			matched = true
		case "expire":
			matched = true
			if n > 0 {
				exp := n
				out.Expire = &exp
			} else {
				out.Expire = nil
			}
		}
	}
	if !matched {
		return nil, false
	}
	return &out, true
}

// Format serializes the userinfo into a canonical Subscription-Userinfo header
// string safe for database persistence.
func (u Userinfo) Format() string {
	value := fmt.Sprintf("upload=%d; download=%d; total=%d", u.Upload, u.Download, u.Total)
	if u.Expire != nil && *u.Expire > 0 {
		value += fmt.Sprintf("; expire=%d", *u.Expire)
	}
	return value
}

// UsedBytes returns upload + download clamped to math.MaxInt64.
func (u Userinfo) UsedBytes() int64 {
	if u.Upload > math.MaxInt64-u.Download {
		return math.MaxInt64
	}
	return u.Upload + u.Download
}

// maxExactInt64Float is the largest float64 strictly less than 2^63, preventing
// signed int64 overflow when converting scientific-notation header counters.
const maxExactInt64Float = 9223372036854774784.0

func parseNonNegativeInt64(raw string) (int64, bool) {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return n, n >= 0
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > maxExactInt64Float {
		return 0, false
	}
	return int64(f), true
}
