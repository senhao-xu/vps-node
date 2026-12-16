package main

import (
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

	"vps-node/internal/agentupdate"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	seed, err := base64.StdEncoding.DecodeString(os.Getenv("AGENT_UPDATE_SEED"))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("AGENT_UPDATE_SEED must be 32 bytes encoded as base64")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if len(args) == 1 && args[0] == "public" {
		fmt.Println(base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
		return nil
	}
	if len(args) != 4 {
		return errors.New("usage: sign-agent-update public | VERSION ARCH BINARY OUTPUT_PREFIX")
	}
	input, err := os.Open(args[2])
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.Create(args[3] + ".gz")
	if err != nil {
		return err
	}
	zipper := gzip.NewWriter(output)
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(zipper, hash), input)
	if err := errors.Join(err, zipper.Close(), output.Close()); err != nil {
		return err
	}
	manifest := agentupdate.Manifest{Version: args[0], Arch: args[1], Size: size, SHA256: hex.EncodeToString(hash.Sum(nil))}
	manifest.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, manifest.Message()))
	if err := agentupdate.Verify(manifest, args[0], args[1]); err != nil {
		return err
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	return os.WriteFile(args[3]+".json", data, 0644)
}
