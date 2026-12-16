package agentupdate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func signedFixture(test *testing.T, version string, body []byte) Manifest {
	test.Helper()
	key, secret, err := ed25519.GenerateKey(nil)
	if err != nil {
		test.Fatal(err)
	}
	original := publicKey
	test.Cleanup(func() { publicKey = original })
	publicKey = base64.StdEncoding.EncodeToString(key)
	manifest := Manifest{Version: version, Arch: runtime.GOARCH, SHA256: fmt.Sprintf("%x", sha256.Sum256(body)), Size: int64(len(body))}
	manifest.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(secret, manifest.Message()))
	return manifest
}

func TestBundleSignature(test *testing.T) {
	body := []byte("binary")
	manifest := signedFixture(test, "abcdef1", body)
	dir := test.TempDir()
	base := filepath.Join(dir, runtime.GOARCH)
	data, err := json.Marshal(manifest)
	if err != nil || os.WriteFile(base+".json", data, 0600) != nil {
		test.Fatal("cannot create manifest")
	}
	stream, err := io.ReadAll(compressedStream(body))
	if err != nil || os.WriteFile(base+".gz", stream, 0600) != nil {
		test.Fatal("cannot create bundle")
	}
	if got, path, err := loadBundle(dir, manifest.Version, manifest.Arch); err != nil || got != manifest || path != base+".gz" {
		test.Fatalf("valid bundle: %v, %v, %s", err, got, path)
	}
	for _, change := range []func(*Manifest){
		func(value *Manifest) { value.Size++ },
		func(value *Manifest) {
			value.Arch = "arm64"
			if manifest.Arch == "arm64" {
				value.Arch = "amd64"
			}
		},
		func(value *Manifest) { value.Version = "v2.0.0" },
		func(value *Manifest) { value.SHA256 = fmt.Sprintf("%064d", 0) },
		func(value *Manifest) { value.Signature = "" },
	} {
		changed := manifest
		change(&changed)
		if Verify(changed, changed.Version, changed.Arch) == nil {
			test.Fatal("forged manifest accepted")
		}
	}
	for _, input := range [][]byte{stream[:len(stream)-1], append(stream, stream...), {1, 2}} {
		if Extract(manifest, bytes.NewReader(input), io.Discard) == nil {
			test.Fatal("malformed gzip accepted")
		}
	}
	var destination bytes.Buffer
	if Extract(manifest, compressedStream(bytes.Repeat(body, 1000)), &destination) == nil || int64(destination.Len()) > manifest.Size+1 {
		test.Fatal("unbounded extraction")
	}
	publicKey = ""
	if Enabled() || Verify(manifest, manifest.Version, manifest.Arch) == nil {
		test.Fatal("missing key accepted")
	}
}
