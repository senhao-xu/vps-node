package agentupdate

import (
	"bufio"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

const maxBinarySize = 128 << 20

var (
	publicKey        string
	buildVersion     = regexp.MustCompile(`^(v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?|[a-f0-9]{7,40})$`)
	errInvalidBundle = errors.New("invalid agent update bundle")
)

type Manifest struct {
	Version   string `json:"version"`
	Arch      string `json:"arch"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

func (manifest Manifest) Message() []byte {
	return fmt.Appendf(nil, "vps-node-agent/v1\nlinux\n%s\n%s\n%d\n%s\n", manifest.Version, manifest.Arch, manifest.Size, manifest.SHA256)
}

func Enabled() bool {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	return err == nil && len(key) == ed25519.PublicKeySize
}

func Verify(manifest Manifest, version, arch string) error {
	if manifest.Version != version || !buildVersion.MatchString(version) || len(version) > 64 ||
		manifest.Arch != arch || (arch != "amd64" && arch != "arm64") ||
		manifest.Size <= 0 || manifest.Size > maxBinarySize || len(manifest.SHA256) != sha256.Size*2 {
		return errInvalidBundle
	}
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return errInvalidBundle
	}
	signature, err := base64.StdEncoding.DecodeString(manifest.Signature)
	if err != nil || !ed25519.Verify(key, manifest.Message(), signature) {
		return errInvalidBundle
	}
	return nil
}

func LoadBundle(version, arch string) (Manifest, string, error) {
	dir := strings.TrimSpace(os.Getenv("PANEL_AGENT_UPDATES_DIR"))
	if dir == "" {
		dir = "/agent-updates"
	}
	return loadBundle(dir, version, arch)
}

func loadBundle(dir, version, arch string) (Manifest, string, error) {
	var manifest Manifest
	if !Enabled() || (arch != "amd64" && arch != "arm64") {
		return manifest, "", errInvalidBundle
	}
	base := filepath.Join(dir, arch)
	data, err := os.ReadFile(base + ".json")
	if err != nil || json.Unmarshal(data, &manifest) != nil || Verify(manifest, version, arch) != nil {
		return Manifest{}, "", errInvalidBundle
	}
	path := base + ".gz"
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBinarySize {
		return Manifest{}, "", errInvalidBundle
	}
	return manifest, path, nil
}

func VerifyFile(manifest Manifest, path string) error {
	if err := Verify(manifest, manifest.Version, runtime.GOARCH); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != manifest.Size {
		return errInvalidBundle
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return copyVerified(manifest, file, io.Discard)
}

func Extract(manifest Manifest, compressed io.Reader, destination io.Writer) error {
	if manifest.Size <= 0 || manifest.Size > maxBinarySize {
		return errInvalidBundle
	}
	limited := &io.LimitedReader{R: compressed, N: maxBinarySize + 1}
	input := bufio.NewReader(limited)
	reader, err := gzip.NewReader(input)
	if err != nil {
		return err
	}
	defer reader.Close()
	reader.Multistream(false)
	if err := copyVerified(manifest, reader, destination); err != nil {
		return err
	}
	if _, err := input.ReadByte(); err != io.EOF || limited.N <= 0 {
		return errInvalidBundle
	}
	return nil
}

type parsedSemver struct {
	major, minor, patch int
	prerelease          string
}

func parseSemver(raw string) (parsedSemver, bool) {
	trimmed := strings.TrimPrefix(raw, "v")
	if trimmed == "" || trimmed[0] < '0' || trimmed[0] > '9' {
		return parsedSemver{}, false
	}
	core, pre, _ := strings.Cut(trimmed, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return parsedSemver{}, false
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" {
			return parsedSemver{}, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return parsedSemver{}, false
		}
		nums[i] = n
	}
	return parsedSemver{major: nums[0], minor: nums[1], patch: nums[2], prerelease: pre}, true
}

func comparePrerelease(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		an, aErr := strconv.Atoi(as[i])
		bn, bErr := strconv.Atoi(bs[i])
		switch {
		case aErr == nil && bErr == nil:
			if an < bn {
				return -1
			}
			return 1
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		case as[i] < bs[i]:
			return -1
		default:
			return 1
		}
	}
	if len(as) < len(bs) {
		return -1
	}
	return 1
}

// isDowngrade reports whether moving from current to target is a downgrade:
// either both are semantic versions and target is strictly older, or current
// is a semantic release version and target is an unversioned commit-hash build.
func isDowngrade(current, target string) bool {
	cur, okA := parseSemver(current)
	tgt, okB := parseSemver(target)
	if okA && !okB {
		return true
	}
	if !okA || !okB {
		return false
	}
	if tgt.major != cur.major {
		return tgt.major < cur.major
	}
	if tgt.minor != cur.minor {
		return tgt.minor < cur.minor
	}
	if tgt.patch != cur.patch {
		return tgt.patch < cur.patch
	}
	return comparePrerelease(tgt.prerelease, cur.prerelease) < 0
}

func copyVerified(manifest Manifest, source io.Reader, destination io.Writer) error {
	hash := sha256.New()
	count, err := io.Copy(io.MultiWriter(hash, destination), io.LimitReader(source, manifest.Size+1))
	if err != nil || count != manifest.Size || hex.EncodeToString(hash.Sum(nil)) != manifest.SHA256 {
		return errInvalidBundle
	}
	return nil
}
