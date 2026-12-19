package urltest

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	M "github.com/sagernet/sing/common/metadata"
)

type delayedDialer struct {
	dialDelay time.Duration
	dialCount atomic.Int32
}

func (d *delayedDialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	d.dialCount.Add(1)
	if d.dialDelay > 0 {
		select {
		case <-time.After(d.dialDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return (&net.Dialer{}).DialContext(ctx, network, destination.String())
}

func (d *delayedDialer) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	return nil, context.Canceled
}

func TestURLTestUnifiedDelayExcludesDialOverhead(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	dialer := &delayedDialer{dialDelay: 250 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	delay, err := URLTest(ctx, srv.URL, dialer)
	if err != nil {
		t.Fatalf("URLTest failed: %v", err)
	}
	if dialer.dialCount.Load() != 1 {
		t.Fatalf("expected exactly 1 proxy dial, got %d", dialer.dialCount.Load())
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 requests on keep-alive connection, got %d", hits.Load())
	}
	if delay == 0 || delay >= 150 {
		t.Fatalf("expected unified delay to exclude 250ms dial overhead (<150ms), got %dms", delay)
	}
}

func TestURLTestUnifiedDelayHTTPS(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	dialer := &delayedDialer{dialDelay: 200 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	delay, err := URLTest(ctx, srv.URL, dialer)
	if err != nil {
		t.Fatalf("HTTPS URLTest failed: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 HTTPS requests on keep-alive connection, got %d", hits.Load())
	}
	if delay == 0 || delay >= 150 {
		t.Fatalf("expected HTTPS unified delay <150ms, got %dms", delay)
	}
}

func TestURLTestFallsBackWhenServerClosesKeepAlive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	dialer := &delayedDialer{dialDelay: 150 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	delay, err := URLTest(ctx, srv.URL, dialer)
	if err != nil {
		t.Fatalf("URLTest should fall back to Pass 1 when keep-alive is closed, got err: %v", err)
	}
	if delay == 0 || delay >= 120 {
		t.Fatalf("expected fallback delay to still exclude dial overhead (<120ms), got %dms", delay)
	}
}
