//go:build with_utls

package tls

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	utls "github.com/metacubex/utls"
	legacyreality "github.com/sagernet/reality"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	"golang.org/x/net/http2"
)

func generateTestCertPEM(t *testing.T, dnsName string) (certPEM []byte, tlsCert tls.Certificate, utlsCert utls.Certificate) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: dnsName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		DNSNames:              []string{dnsName},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	utlsCert, err = utls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return certPEM, tlsCert, utlsCert
}

// startTargetServer starts a TLS 1.3 camouflage target server supporting X25519MLKEM768.
func startTargetServer(t *testing.T, cert utls.Certificate) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	cfg := &utls.Config{
		Certificates:     []utls.Certificate{cert},
		MinVersion:       utls.VersionTLS13,
		NextProtos:       []string{"h2", "http/1.1"},
		CurvePreferences: []utls.CurveID{utls.X25519MLKEM768, utls.X25519},
	}
	h2Srv := &http2.Server{}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				tlsConn := utls.Server(conn, cfg)
				if err := tlsConn.Handshake(); err != nil {
					return
				}
				h2Srv.ServeConn(tlsConn, &http2.ServeConnOpts{
					Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.WriteHeader(http.StatusOK)
					}),
				})
			}(c)
		}
	}()
	return ln.Addr().String()
}

type replayConn struct {
	net.Conn
	buf []byte
}

func (c *replayConn) Read(p []byte) (int, error) {
	if len(c.buf) > 0 {
		n := copy(p, c.buf)
		c.buf = c.buf[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

// parseClientHelloKeyShares extracts key_share groups and lengths from a raw TLS ClientHello record.
func parseClientHelloKeyShares(record []byte) ([]utls.KeyShare, error) {
	if len(record) < 9 || record[0] != 22 || record[5] != 1 {
		return nil, errors.New("not a ClientHello record")
	}
	recLen := int(binary.BigEndian.Uint16(record[3:5]))
	if len(record) < 5+recLen {
		return nil, errors.New("truncated record")
	}
	p := record[9 : 5+recLen] // skip record header(5) + handshake type(1) + length(3)
	if len(p) < 34 {
		return nil, errors.New("short ClientHello")
	}
	p = p[34:] // version(2) + random(32)
	if len(p) < 1 {
		return nil, errors.New("missing session id len")
	}
	sidLen := int(p[0])
	p = p[1:]
	if len(p) < sidLen+2 {
		return nil, errors.New("short session id")
	}
	p = p[sidLen:]
	csLen := int(binary.BigEndian.Uint16(p[:2]))
	p = p[2:]
	if len(p) < csLen+1 {
		return nil, errors.New("short cipher suites")
	}
	p = p[csLen:]
	compLen := int(p[0])
	p = p[1:]
	if len(p) < compLen+2 {
		return nil, errors.New("short compression")
	}
	p = p[compLen:]
	extTotalLen := int(binary.BigEndian.Uint16(p[:2]))
	p = p[2:]
	if len(p) < extTotalLen {
		return nil, errors.New("short extensions")
	}
	p = p[:extTotalLen]
	for len(p) >= 4 {
		extType := binary.BigEndian.Uint16(p[:2])
		extLen := int(binary.BigEndian.Uint16(p[2:4]))
		p = p[4:]
		if len(p) < extLen {
			return nil, errors.New("short extension body")
		}
		if extType == 51 { // key_share
			body := p[:extLen]
			if len(body) < 2 {
				return nil, errors.New("short key_share")
			}
			ksLen := int(binary.BigEndian.Uint16(body[:2]))
			body = body[2:]
			if len(body) < ksLen {
				return nil, errors.New("truncated key_share list")
			}
			body = body[:ksLen]
			var shares []utls.KeyShare
			for len(body) >= 4 {
				group := utls.CurveID(binary.BigEndian.Uint16(body[:2]))
				klen := int(binary.BigEndian.Uint16(body[2:4]))
				body = body[4:]
				if len(body) < klen {
					return nil, errors.New("truncated key_share entry")
				}
				shares = append(shares, utls.KeyShare{Group: group, Data: body[:klen]})
				body = body[klen:]
			}
			return shares, nil
		}
		p = p[extLen:]
	}
	return nil, errors.New("no key_share extension")
}

// hasStrictMLKEMBeforeX25519 mirrors xtls/reality v26.11.9 server validation.
func hasStrictMLKEMBeforeX25519(shares []utls.KeyShare) bool {
	seenMLKEM := false
	seenX25519 := false
	for _, ks := range shares {
		if ks.Group == utls.X25519MLKEM768 && len(ks.Data) == 1184+32 {
			if seenMLKEM {
				return false
			}
			seenMLKEM = true
			continue
		}
		if ks.Group == utls.X25519 && len(ks.Data) == 32 {
			if seenX25519 {
				return false
			}
			seenX25519 = true
			break
		}
	}
	return seenMLKEM
}

func readFirstTLSRecord(conn net.Conn) ([]byte, error) {
	hdr := make([]byte, 5)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		return nil, err
	}
	recLen := int(binary.BigEndian.Uint16(hdr[3:5]))
	body := make([]byte, recLen)
	if _, err := io.ReadFull(conn, body); err != nil {
		return nil, err
	}
	return append(hdr, body...), nil
}

// startModernStrictRealityServer simulates PhoenixNil/Xray-core v26.11.9 (xtls/reality)
// which strictly requires X25519MLKEM768 before optional X25519 in ClientHello.key_shares.
func startModernStrictRealityServer(t *testing.T, targetAddr string, privKey []byte, shortID [8]byte) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	rcfg := &utls.RealityConfig{
		DialContext: (&net.Dialer{}).DialContext,
		Type:        "tcp",
		Dest:        targetAddr,
		ServerNames: map[string]bool{"example.com": true},
		PrivateKey:  privKey,
		ShortIds:    map[[8]byte]bool{shortID: true},
		Config: utls.Config{
			SessionTicketsDisabled: true,
		},
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				rec, err := readFirstTLSRecord(conn)
				if err != nil {
					return
				}
				rc := &replayConn{Conn: conn, buf: rec}
				shares, err := parseClientHelloKeyShares(rec)
				if err != nil || !hasStrictMLKEMBeforeX25519(shares) {
					// Simulate xtls/reality rejecting outdated ClientHello and falling back to target.
					targetConn, err := net.Dial("tcp", targetAddr)
					if err != nil {
						return
					}
					defer targetConn.Close()
					go io.Copy(targetConn, rc)
					io.Copy(conn, targetConn)
					return
				}
				sConn, err := utls.RealityServer(context.Background(), rc, rcfg)
				if err != nil {
					return
				}
				defer sConn.Close()
				buf := make([]byte, 4)
				if _, err := io.ReadFull(sConn, buf); err != nil {
					return
				}
				_, _ = sConn.Write([]byte("pong"))
			}(c)
		}
	}()
	return ln.Addr().String()
}

// startLegacyRealityServer runs the actual 2023 github.com/sagernet/reality server
// against an MLKEM768-capable camouflage target.
func startLegacyRealityServer(t *testing.T, targetAddr string, privKey []byte, shortID [8]byte) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	rcfg := &legacyreality.Config{
		DialContext:            (&net.Dialer{}).DialContext,
		Type:                   "tcp",
		Dest:                   targetAddr,
		ServerNames:            map[string]bool{"example.com": true},
		PrivateKey:             privKey,
		ShortIds:               map[[8]byte]bool{shortID: true},
		SessionTicketsDisabled: true,
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sConn, err := legacyreality.Server(context.Background(), conn, rcfg)
				if err != nil {
					return
				}
				defer sConn.Close()
				buf := make([]byte, 4)
				if _, err := io.ReadFull(sConn, buf); err != nil {
					return
				}
				_, _ = sConn.Write([]byte("pong"))
			}(c)
		}
	}()
	return ln.Addr().String()
}

type countingDialer struct {
	dials atomic.Int32
}

func (d *countingDialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	d.dials.Add(1)
	return (&net.Dialer{}).DialContext(ctx, network, destination.String())
}

func (d *countingDialer) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	return nil, errors.New("unsupported")
}

func newTestRealityClient(t *testing.T, certPEM []byte, pubKey []byte, shortID [8]byte, fp string) *RealityClientConfig {
	t.Helper()
	opts := option.OutboundTLSOptions{
		Enabled:     true,
		ServerName:  "example.com",
		Certificate: option.Listable[string]{string(certPEM)},
		UTLS: &option.OutboundUTLSOptions{
			Enabled:     true,
			Fingerprint: fp,
		},
		Reality: &option.OutboundRealityOptions{
			Enabled:   true,
			PublicKey: base64.RawURLEncoding.EncodeToString(pubKey),
			ShortID:   hex.EncodeToString(shortID[:]),
		},
	}
	rc, err := NewRealityClient(context.Background(), "example.com", opts)
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

func verifyEcho(t *testing.T, conn net.Conn) {
	t.Helper()
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	resp := make([]byte, 4)
	if _, err := io.ReadFull(conn, resp); err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if string(resp) != "pong" {
		t.Fatalf("unexpected response: %q", string(resp))
	}
}

func TestRealityClient_ModernStrictServer_AllFingerprints(t *testing.T) {
	certPEM, _, utlsCert := generateTestCertPEM(t, "example.com")
	targetAddr := startTargetServer(t, utlsCert)

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var shortID [8]byte
	copy(shortID[:], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	serverAddr := startModernStrictRealityServer(t, targetAddr, priv.Bytes(), shortID)

	fingerprints := []string{"", "chrome", "firefox", "edge", "safari", "ios", "random", "randomized", "chrome_pq"}
	for _, fp := range fingerprints {
		t.Run("fp="+fp, func(t *testing.T) {
			rc := newTestRealityClient(t, certPEM, priv.PublicKey().Bytes(), shortID, fp)
			dialer := &countingDialer{}
			conn, err := DialHandshake(context.Background(), dialer, M.ParseSocksaddr(serverAddr), rc)
			if err != nil {
				t.Fatalf("DialHandshake failed for fp=%q: %v", fp, err)
			}
			verifyEcho(t, conn)
			if got := dialer.dials.Load(); got != 1 {
				t.Fatalf("expected 1 dial for modern server, got %d", got)
			}
		})
	}
}

func TestRealityClient_LegacyServer_FallbackAndCache(t *testing.T) {
	certPEM, _, utlsCert := generateTestCertPEM(t, "example.com")
	targetAddr := startTargetServer(t, utlsCert)

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var shortID [8]byte
	copy(shortID[:], []byte{8, 7, 6, 5, 4, 3, 2, 1})
	serverAddr := startLegacyRealityServer(t, targetAddr, priv.Bytes(), shortID)

	rc := newTestRealityClient(t, certPEM, priv.PublicKey().Bytes(), shortID, "chrome")
	dialer := &countingDialer{}

	// First connection: tries MLKEM768 -> legacy server falls back -> retries without MLKEM768 -> succeeds.
	conn1, err := DialHandshake(context.Background(), dialer, M.ParseSocksaddr(serverAddr), rc)
	if err != nil {
		t.Fatalf("first DialHandshake to legacy server failed: %v", err)
	}
	verifyEcho(t, conn1)
	if got := dialer.dials.Load(); got != 2 {
		t.Fatalf("expected 2 dials on initial legacy detection, got %d", got)
	}
	if !rc.preferNoMLKEM.Load() {
		t.Fatal("expected preferNoMLKEM to be cached as true")
	}

	// Second connection: directly skips MLKEM768 in 1 dial.
	conn2, err := DialHandshake(context.Background(), dialer, M.ParseSocksaddr(serverAddr), rc)
	if err != nil {
		t.Fatalf("second DialHandshake to legacy server failed: %v", err)
	}
	verifyEcho(t, conn2)
	if got := dialer.dials.Load(); got != 3 {
		t.Fatalf("expected 1 additional dial on cached legacy connection (total 3), got %d", got)
	}
}

func TestRealityClient_UpgradedServerRecovery(t *testing.T) {
	certPEM, _, utlsCert := generateTestCertPEM(t, "example.com")
	targetAddr := startTargetServer(t, utlsCert)

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var shortID [8]byte
	copy(shortID[:], []byte{1, 1, 2, 2, 3, 3, 4, 4})
	serverAddr := startModernStrictRealityServer(t, targetAddr, priv.Bytes(), shortID)

	rc := newTestRealityClient(t, certPEM, priv.PublicKey().Bytes(), shortID, "chrome")
	rc.preferNoMLKEM.Store(true) // Simulate previously cached legacy preference before server upgrade.

	dialer := &countingDialer{}
	conn1, err := DialHandshake(context.Background(), dialer, M.ParseSocksaddr(serverAddr), rc)
	if err != nil {
		t.Fatalf("DialHandshake recovery to upgraded server failed: %v", err)
	}
	verifyEcho(t, conn1)
	if rc.preferNoMLKEM.Load() {
		t.Fatal("expected preferNoMLKEM to reset to false after upgraded server succeeded")
	}
	if got := dialer.dials.Load(); got != 2 {
		t.Fatalf("expected 2 dials during upgrade recovery, got %d", got)
	}

	conn2, err := DialHandshake(context.Background(), dialer, M.ParseSocksaddr(serverAddr), rc)
	if err != nil {
		t.Fatalf("second DialHandshake after recovery failed: %v", err)
	}
	verifyEcho(t, conn2)
	if got := dialer.dials.Load(); got != 3 {
		t.Fatalf("expected 1 additional dial after recovery (total 3), got %d", got)
	}
}
