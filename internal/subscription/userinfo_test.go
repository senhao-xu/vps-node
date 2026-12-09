package subscription

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestParseUserinfo(t *testing.T) {
	t.Run("standard header with expire", func(t *testing.T) {
		u, ok := ParseUserinfo("upload=1024; download=2048; total=10737418240; expire=1798761600")
		if !ok || u == nil {
			t.Fatal("expected valid userinfo")
		}
		if u.Upload != 1024 || u.Download != 2048 || u.Total != 10737418240 || u.UsedBytes() != 3072 {
			t.Fatalf("unexpected bytes: %+v", u)
		}
		if u.Expire == nil || *u.Expire != 1798761600 {
			t.Fatalf("unexpected expire: %+v", u.Expire)
		}
		want := "upload=1024; download=2048; total=10737418240; expire=1798761600"
		if got := u.Format(); got != want {
			t.Fatalf("format: got %q want %q", got, want)
		}
	})

	t.Run("case insensitive whitespace scientific notation and zero expire", func(t *testing.T) {
		u, ok := ParseUserinfo("  UPLOAD = 1.5e3 ; Download=2.5e3; Total=1e11; Expire=0; reset_day=1; ")
		if !ok || u == nil {
			t.Fatal("expected valid userinfo")
		}
		if u.Upload != 1500 || u.Download != 2500 || u.Total != 100000000000 {
			t.Fatalf("unexpected values: %+v", u)
		}
		if u.Expire != nil {
			t.Fatalf("zero expire must be nil, got %v", *u.Expire)
		}
		if got := u.Format(); got != "upload=1500; download=2500; total=100000000000" {
			t.Fatalf("format: %q", got)
		}
	})

	t.Run("all zero header stays valid and round-trips", func(t *testing.T) {
		u, ok := ParseUserinfo("upload=0; download=0; total=0")
		if !ok || u == nil {
			t.Fatal("all-zero header should parse as valid")
		}
		reparsed, ok := ParseUserinfo(u.Format())
		if !ok || reparsed.Upload != 0 || reparsed.Download != 0 || reparsed.Total != 0 || reparsed.Expire != nil {
			t.Fatalf("round-trip failed: %+v %v", reparsed, ok)
		}
	})

	t.Run("ignores negative and malformed tokens", func(t *testing.T) {
		u, ok := ParseUserinfo("upload=-10; download=abc; total=5000; expire=nan")
		if !ok || u == nil {
			t.Fatal("expected valid partial userinfo")
		}
		if u.Upload != 0 || u.Download != 0 || u.Total != 5000 || u.Expire != nil {
			t.Fatalf("unexpected partial: %+v", u)
		}
	})

	t.Run("rejects empty or unrecognized headers", func(t *testing.T) {
		for _, raw := range []string{"", "   ", "foo=123", "upload=-1; total=notanumber", "upload=1e30", "total=Inf"} {
			if u, ok := ParseUserinfo(raw); ok || u != nil {
				t.Fatalf("expected invalid for %q, got %+v", raw, u)
			}
		}
	})

	t.Run("bounds expire to representable RFC3339 seconds", func(t *testing.T) {
		// In-range values survive parsing and Format round-trip.
		for _, exp := range []int64{1, 1798761600, 253402300799} {
			u, ok := ParseUserinfo("upload=1; expire=" + strconv.FormatInt(exp, 10))
			if !ok || u == nil || u.Expire == nil || *u.Expire != exp {
				t.Fatalf("expire %d must be kept, got %+v ok=%v", exp, u, ok)
			}
			reparsed, ok := ParseUserinfo(u.Format())
			if !ok || reparsed.Expire == nil || *reparsed.Expire != exp {
				t.Fatalf("expire %d round-trip failed: %q %+v", exp, u.Format(), reparsed)
			}
		}
		// Out-of-range values mean "no expiry" (nil), and Format drops them so
		// a persisted value can never re-surface as a 5-digit year.
		for _, exp := range []int64{0, -1, 253402300800, 1798761600000, 9223372036854775807} {
			u, ok := ParseUserinfo("upload=1; expire=" + strconv.FormatInt(exp, 10))
			if !ok || u == nil || u.Expire != nil {
				t.Fatalf("expire %d must be treated as no expiry, got %+v ok=%v", exp, u, ok)
			}
			if strings.Contains(u.Format(), "expire") {
				t.Fatalf("format must omit out-of-range expire %d: %q", exp, u.Format())
			}
		}
		// Scientific-notation overflow (e.g. millisecond-style floats).
		if u, ok := ParseUserinfo("upload=1; expire=1.7987616e12"); !ok || u == nil || u.Expire != nil {
			t.Fatalf("float out-of-range expire must be nil, got %+v ok=%v", u, ok)
		}
		huge := int64(math.MaxInt64)
		u := Userinfo{Upload: 1, Expire: &huge}
		if strings.Contains(u.Format(), "expire") {
			t.Fatalf("format must drop unrepresentable expire: %q", u.Format())
		}
	})

	t.Run("used bytes clamps overflow", func(t *testing.T) {
		u := Userinfo{Upload: math.MaxInt64 - 5, Download: 100}
		if got := u.UsedBytes(); got != math.MaxInt64 {
			t.Fatalf("expected MaxInt64 clamp, got %d", got)
		}
	})
}
