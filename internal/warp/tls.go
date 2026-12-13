package warp

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	utls "github.com/metacubex/utls"
)

// WARP tunnel defaults from Cloudflare's device config.
const (
	DefaultEndpointHost = "engage.cloudflareclient.com"
	DefaultEndpointPort = 2408

	warpTLSHandshakeTimeout = 10 * time.Second
)

var (
	warpSessionCache = utls.NewLRUClientSessionCache(64)
	warpDialer       = &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
)

func ecdhX25519Generate() (*ecdh.PrivateKey, error) {
	return ecdh.X25519().GenerateKey(rand.Reader)
}

type netConn = net.Conn

func utlsHTTPClient(_ Params) *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12},
			DialTLSContext:        dialWarpTLS,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          4,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   warpTLSHandshakeTimeout,
			ExpectContinueTimeout: time.Second,
		},
	}
}

func dialWarpTLS(ctx context.Context, network, address string) (net.Conn, error) {
	rawConn, err := warpDialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	serverName, _, err := net.SplitHostPort(address)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("split TLS address: %w", err)
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, warpTLSHandshakeTimeout)
	defer cancel()
	tlsConn, err := handshakeWarpTLS(handshakeCtx, rawConn, serverName)
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return tlsConn, nil
}

func handshakeWarpTLS(ctx context.Context, rawConn net.Conn, serverName string) (*utls.UConn, error) {
	config := &utls.Config{
		ServerName:         serverName,
		MinVersion:         utls.VersionTLS12,
		MaxVersion:         utls.VersionTLS12,
		NextProtos:         []string{"http/1.1"},
		ClientSessionCache: warpSessionCache,
	}
	conn := utls.UClient(rawConn, config, utls.HelloCustom)
	if err := conn.ApplyPreset(warpClientHelloSpec()); err != nil {
		return nil, fmt.Errorf("apply WARP TLS fingerprint: %w", err)
	}
	conn.HandshakeState.Hello.SessionId = nil
	if err := conn.BuildHandshakeState(); err != nil {
		return nil, fmt.Errorf("build WARP TLS ClientHello: %w", err)
	}
	if warpSessionTicketPresent(conn) {
		sessionID := make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, sessionID); err != nil {
			return nil, fmt.Errorf("generate TLS session ID: %w", err)
		}
		conn.HandshakeState.Hello.SessionId = sessionID
		if err := conn.MarshalClientHello(); err != nil {
			return nil, fmt.Errorf("marshal resumed WARP TLS ClientHello: %w", err)
		}
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("WARP TLS handshake: %w", err)
	}
	return conn, nil
}

func warpSessionTicketPresent(conn *utls.UConn) bool {
	for _, extension := range conn.Extensions {
		if ticket, ok := extension.(*utls.SessionTicketExtension); ok && len(ticket.Ticket) > 0 {
			return true
		}
	}
	return false
}

// This ClientHello spec follows wgcf v2.3.0's MIT-licensed implementation
// (ViRb3/wgcf, cloudflare/api.go). It is TLS 1.2 only and was specifically
// adopted there after Cloudflare began returning 429 to ordinary Go TLS
// ClientHellos in July–September 2026.
func warpClientHelloSpec() *utls.ClientHelloSpec {
	return &utls.ClientHelloSpec{
		TLSVersMin: utls.VersionTLS12,
		TLSVersMax: utls.VersionTLS12,
		CipherSuites: []uint16{
			utls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			utls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		},
		CompressionMethods: []uint8{0},
		Extensions: []utls.TLSExtension{
			&utls.SNIExtension{},
			&utls.ExtendedMasterSecretExtension{},
			&utls.RenegotiationInfoExtension{Renegotiation: utls.RenegotiateNever},
			&utls.SupportedCurvesExtension{Curves: []utls.CurveID{utls.X25519, utls.CurveP256, utls.CurveP384}},
			&utls.SupportedPointsExtension{SupportedPoints: []uint8{0}},
			&utls.SessionTicketExtension{},
			&utls.ALPNExtension{AlpnProtocols: []string{"http/1.1"}},
			&utls.StatusRequestExtension{},
			&utls.SignatureAlgorithmsExtension{SupportedSignatureAlgorithms: []utls.SignatureScheme{
				utls.ECDSAWithP256AndSHA256,
				utls.PSSWithSHA256,
				utls.PKCS1WithSHA256,
				utls.ECDSAWithP384AndSHA384,
				utls.PSSWithSHA384,
				utls.PKCS1WithSHA384,
				utls.PSSWithSHA512,
				utls.PKCS1WithSHA512,
				utls.PKCS1WithSHA1,
			}},
			&utls.UtlsPaddingExtension{GetPaddingLen: utls.BoringPaddingStyle},
		},
	}
}
