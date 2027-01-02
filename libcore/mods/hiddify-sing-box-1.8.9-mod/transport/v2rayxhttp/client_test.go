package v2rayxhttp

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing-box/common/tls"
	"github.com/sagernet/sing-box/option"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing-vmess/vless"
)

func TestParsePaddingRange(t *testing.T) {
	if min, max := parsePaddingRange(""); min != 100 || max != 1000 {
		t.Fatalf("expected 100-1000, got %d-%d", min, max)
	}
	if min, max := parsePaddingRange("256"); min != 256 || max != 256 {
		t.Fatalf("expected 256-256, got %d-%d", min, max)
	}
	if min, max := parsePaddingRange("500-200"); min != 200 || max != 500 {
		t.Fatalf("expected 200-500, got %d-%d", min, max)
	}
}

func TestLiveXHTTPRealityDial(t *testing.T) {
	if os.Getenv("LIVE_XHTTP_TEST") != "1" {
		t.Skip("set LIVE_XHTTP_TEST=1 to run live network interop test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	tlsConfig, err := tls.NewClient(ctx, "lax1.vltoday.uk", option.OutboundTLSOptions{
		Enabled:    true,
		ServerName: "www.intel.com",
		UTLS: &option.OutboundUTLSOptions{
			Enabled:     true,
			Fingerprint: "chrome",
		},
		Reality: &option.OutboundRealityOptions{
			Enabled:   true,
			PublicKey: "KK0EJYWGolH8tWDi_cxptquExGCPdv5d17FBLUCONBA",
			ShortID:   "be8758f6f2",
		},
	})
	if err != nil {
		t.Fatalf("tls.NewClient failed: %v", err)
	}

	serverAddr := M.ParseSocksaddrHostPort("lax1.vltoday.uk", 22802)
	transport, err := NewClient(ctx, N.SystemDialer, serverAddr, option.V2RayXHTTPOptions{
		Host: "lax1.vltoday.uk",
		Path: "/154j",
		Mode: "auto",
	}, tlsConfig)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer transport.Close()

	vlessClient, err := vless.NewClient("20c5b950-54cb-4e96-8875-91090bb242b4", "", nil)
	if err != nil {
		t.Fatalf("vless.NewClient failed: %v", err)
	}

	httpClient := &http.Client{
		Timeout: 12 * time.Second,
		Transport: &http.Transport{
			DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
				tConn, err := transport.DialContext(dctx)
				if err != nil {
					return nil, err
				}
				return vlessClient.DialConn(tConn, M.ParseSocksaddr(addr))
			},
		},
	}

	resp, err := httpClient.Get("http://cp.cloudflare.com")
	if err != nil {
		t.Fatalf("GET http://cp.cloudflare.com via XHTTP+Reality failed: %v", err)
	}
	defer resp.Body.Close()
	t.Logf("LIVE XHTTP+Reality SUCCESS! HTTP status: %s", resp.Status)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected HTTP status: %s", resp.Status)
	}

	// Diagnostic: measure raw TCP dial + Reality handshake + ALPN directly
	tDial0 := time.Now()
	rawConn, err := N.SystemDialer.DialContext(ctx, N.NetworkTCP, serverAddr)
	if err != nil {
		t.Fatalf("raw TCP dial failed: %v", err)
	}
	tDial1 := time.Now()
	tlsConn, err := tls.ClientHandshake(ctx, rawConn, tlsConfig)
	if err != nil {
		rawConn.Close()
		t.Fatalf("Reality handshake failed: %v", err)
	}
	tDial2 := time.Now()
	t.Logf("DIAG: rawTCP=%v realityHandshake=%v alpn=%q", tDial1.Sub(tDial0), tDial2.Sub(tDial1), tlsConn.ConnectionState().NegotiatedProtocol)
	_ = tlsConn.Close()

	// Benchmark 6 parallel streams x 3MB = 18MB with multi-H2 pool (stream-one)
	tr, err := NewClient(ctx, N.SystemDialer, serverAddr, option.V2RayXHTTPOptions{
		Host: "lax1.vltoday.uk",
		Path: "/154j",
		Mode: "auto",
	}, tlsConfig)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	defer tr.Close()

	hc := &http.Client{
		Timeout: 25 * time.Second,
		Transport: &http.Transport{
			DisableCompression: true,
			MaxIdleConnsPerHost: 16,
			DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
				tConn, err := tr.DialContext(dctx)
				if err != nil {
					return nil, err
				}
				return vlessClient.DialEarlyConn(tConn, M.ParseSocksaddr(addr))
			},
		},
	}

	const streams = 6
	var totalBytes atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < streams; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			t0 := time.Now()
			r, err := hc.Get("https://speed.cloudflare.com/__down?bytes=3145728")
			if err != nil {
				t.Logf("stream %d err: %v", id, err)
				return
			}
			ttfb := time.Since(t0)
			n, copyErr := io.Copy(io.Discard, r.Body)
			r.Body.Close()
			totalBytes.Add(n)
			t.Logf("stream %d: ttfb=%v total=%v bytes=%.2fMB err=%v", id, ttfb, time.Since(t0), float64(n)/(1024*1024), copyErr)
		}(i)
	}
	wg.Wait()
	dur := time.Since(start)
	mb := float64(totalBytes.Load()) / (1024 * 1024)
	t.Logf("MULTI-H2 POOL 6-STREAM: %.2f MB in %.2fs = %.2f MB/s (%.1f Mbps)", mb, dur.Seconds(), mb/dur.Seconds(), (mb*8)/dur.Seconds())
}
