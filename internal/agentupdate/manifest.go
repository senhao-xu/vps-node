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
)

const maxBinarySize = 128 << 20

var (
	publicKey        string
	buildVersion     = regexp.MustCompile(`^(v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?|[a-f0-9]{7,40})$`)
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
	return loadBundle("/agent-updates", version, arch)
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

func copyVerified(manifest Manifest, source io.Reader, destination io.Writer) error {
	hash := sha256.New()
	count, err := io.Copy(io.MultiWriter(hash, destination), io.LimitReader(source, manifest.Size+1))
	if err != nil || count != manifest.Size || hex.EncodeToString(hash.Sum(nil)) != manifest.SHA256 {
		return errInvalidBundle
	}
	return nil
}
