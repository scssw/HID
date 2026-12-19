package outbound

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type trackingCloseConn struct {
	net.Conn
	closed *atomic.Bool
}

func (c *trackingCloseConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

type trackingDialer struct {
	closed *atomic.Bool
}

func (d trackingDialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, network, destination.String())
	if err != nil {
		return nil, err
	}
	return &trackingCloseConn{Conn: conn, closed: d.closed}, nil
}

func (d trackingDialer) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	return nil, context.Canceled
}

// TestAnyTLSDialOutTLSHandshakeErrorDoesNotPanic verifies that when the TLS
// handshake fails on an AnyTLS outbound (e.g., peer reset, bad certificate,
// incompatible ALPN), DialContext returns an error cleanly and closes the
// underlying TCP connection instead of panicking with a nil pointer dereference.
func TestAnyTLSDialOutTLSHandshakeErrorDoesNotPanic(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			// Send non-TLS bytes and close immediately to force a TLS handshake error.
			_, _ = conn.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n"))
			_ = conn.Close()
		}
	}()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	outbound, err := NewAnyTLS(context.Background(), nil, log.NewNOPFactory().Logger(), "test-anytls", option.AnyTLSOutboundOptions{
		ServerOptions: option.ServerOptions{
			Server:     "127.0.0.1",
			ServerPort: uint16(tcpAddr.Port),
		},
		Password: "test-password",
		OutboundTLSOptionsContainer: option.OutboundTLSOptionsContainer{
			TLS: &option.OutboundTLSOptions{
				Enabled:    true,
				ServerName: "example.com",
				ALPN:       []string{"h3"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewAnyTLS failed: %v", err)
	}
	defer outbound.Close()

	var underlyingClosed atomic.Bool
	outbound.dialer = trackingDialer{closed: &underlyingClosed}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := outbound.DialContext(ctx, N.NetworkTCP, M.ParseSocksaddrHostPort("cp.cloudflare.com", 80))
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil {
		t.Fatal("expected TLS handshake error, got nil")
	}
	if !underlyingClosed.Load() {
		t.Fatal("expected underlying TCP connection to be closed on TLS handshake failure")
	}
}
