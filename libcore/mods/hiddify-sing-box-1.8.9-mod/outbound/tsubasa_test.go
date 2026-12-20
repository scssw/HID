package outbound

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"testing"
	"time"

	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	thkdf "github.com/sagernet/sing-box/transport/tsubasa/compat/hkdf"
	tmlkem "github.com/sagernet/sing-box/transport/tsubasa/compat/mlkem"
	trelay "github.com/sagernet/sing-box/transport/tsubasa/relay"
	tsizing "github.com/sagernet/sing-box/transport/tsubasa/sizing"
	M "github.com/sagernet/sing/common/metadata"
)

func TestTsubasaCompatMLKEMAndHKDF(t *testing.T) {
	// RFC 5869 Test Case 1 (SHA-256)
	ikm, _ := hex.DecodeString("0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b")
	salt, _ := hex.DecodeString("000102030405060708090a0b0c")
	info, _ := hex.DecodeString("f0f1f2f3f4f5f6f7f8f9")
	wantPRK, _ := hex.DecodeString("077709362c2e32df0ddc3f0dc47bba6390b6c73bb50f9c3122ec844ad7c2b3e5")
	wantOKM, _ := hex.DecodeString("3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865")

	prk, err := thkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		t.Fatalf("hkdf.Extract failed: %v", err)
	}
	if !bytes.Equal(prk, wantPRK) {
		t.Fatalf("hkdf.Extract mismatch: got %x, want %x", prk, wantPRK)
	}
	okm, err := thkdf.Expand(sha256.New, prk, string(info), len(wantOKM))
	if err != nil {
		t.Fatalf("hkdf.Expand failed: %v", err)
	}
	if !bytes.Equal(okm, wantOKM) {
		t.Fatalf("hkdf.Expand mismatch: got %x, want %x", okm, wantOKM)
	}

	// ML-KEM-768 keygen -> encap -> decap roundtrip
	dk, err := tmlkem.GenerateKey768()
	if err != nil {
		t.Fatalf("GenerateKey768 failed: %v", err)
	}
	ekBytes := dk.EncapsulationKey().Bytes()
	if len(ekBytes) != tmlkem.EncapsulationKeySize768 {
		t.Fatalf("unexpected ek len: %d", len(ekBytes))
	}
	ek, err := tmlkem.NewEncapsulationKey768(ekBytes)
	if err != nil {
		t.Fatalf("NewEncapsulationKey768 failed: %v", err)
	}
	ss1, ct := ek.Encapsulate()
	if len(ct) != tmlkem.CiphertextSize768 || len(ss1) != tmlkem.SharedKeySize {
		t.Fatalf("unexpected ct/ss len: %d / %d", len(ct), len(ss1))
	}
	ss2, err := dk.Decapsulate(ct)
	if err != nil {
		t.Fatalf("Decapsulate failed: %v", err)
	}
	if !bytes.Equal(ss1, ss2) {
		t.Fatalf("ML-KEM-768 shared secret mismatch")
	}
	if _, err := dk.Decapsulate([]byte{1, 2, 3}); err == nil {
		t.Fatalf("expected error on short ciphertext")
	}
}

func TestTsubasaOutboundValidation(t *testing.T) {
	logger := log.NewNOPFactory().Logger()
	cases := []struct {
		name string
		opts option.TsubasaOutboundOptions
	}{
		{
			name: "missing password",
			opts: option.TsubasaOutboundOptions{
				ServerOptions: option.ServerOptions{Server: "127.0.0.1", ServerPort: 15300},
			},
		},
		{
			name: "bad transport",
			opts: option.TsubasaOutboundOptions{
				ServerOptions: option.ServerOptions{Server: "127.0.0.1", ServerPort: 15300},
				Password:      "secret",
				Transport:     "kcp",
			},
		},
		{
			name: "look quic without sni",
			opts: option.TsubasaOutboundOptions{
				ServerOptions: option.ServerOptions{Server: "127.0.0.1", ServerPort: 15300},
				Password:      "secret",
				Look:          "quic",
			},
		},
		{
			name: "look quic over tcp",
			opts: option.TsubasaOutboundOptions{
				ServerOptions: option.ServerOptions{Server: "127.0.0.1", ServerPort: 15300},
				Password:      "secret",
				Transport:     "tcp",
				Look:          "quic",
				SNI:           "example.com",
			},
		},
		{
			name: "via over tcp",
			opts: option.TsubasaOutboundOptions{
				ServerOptions: option.ServerOptions{Server: "127.0.0.1", ServerPort: 15300},
				Password:      "secret",
				Transport:     "tcp",
				Via:           "relaypw",
			},
		},
	}
	for _, tc := range cases {
		if _, err := NewTsubasa(context.Background(), nil, logger, "test", tc.opts); err == nil {
			t.Errorf("case %q: expected error, got nil", tc.name)
		}
	}
}

func TestTsubasaOutboundEndToEndUDPStreamsAndDatagrams(t *testing.T) {
	const password = "9NhKSr3EPyitX9F4VgCFwkfnb2BHtfbB"

	// 1. Start local TCP echo target
	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp echo: %v", err)
	}
	defer tcpLn.Close()
	go func() {
		for {
			c, err := tcpLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// 2. Start local UDP echo target
	udpEcho, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp echo: %v", err)
	}
	defer udpEcho.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, err := udpEcho.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = udpEcho.WriteTo(buf[:n], addr)
		}
	}()

	// 3. Start real tsubasa UDP server with obfs=tls and streams enabled
	srvUDP, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen tsubasa server: %v", err)
	}
	defer srvUDP.Close()

	srvCfg := trelay.Config{
		PSK:        deriveTsubasaPSK(password),
		MaxWire:    1452,
		Policy:     tsizing.Auto,
		Obfs:       true,
		ObfsPrefix: "tls",
		Streams:    true,
		Reorder:    true,
	}
	dummyUp, _ := net.ResolveUDPAddr("udp", "127.0.0.1:1")
	srv := trelay.NewServer(srvUDP, dummyUp, srvCfg)
	srv.SetTestDialers(
		func(ctx context.Context, addr string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr)
		},
		func(ctx context.Context, addr string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "udp", addr)
		},
	)
	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	go func() { _ = srv.Run(srvCtx) }()

	srvAddr := srvUDP.LocalAddr().(*net.UDPAddr)

	// 4. Create sing-box Tsubasa outbound matching user's URI parameters
	ob, err := NewTsubasa(context.Background(), nil, log.NewNOPFactory().Logger(), "VPS-136", option.TsubasaOutboundOptions{
		ServerOptions: option.ServerOptions{
			Server:     "127.0.0.1",
			ServerPort: uint16(srvAddr.Port),
		},
		Password:   password,
		Transport:  "udp",
		Obfs:       true,
		ObfsPrefix: "tls",
	})
	if err != nil {
		t.Fatalf("NewTsubasa failed: %v", err)
	}
	defer ob.Close()

	// 5. Verify TCP stream echo through tsubasa outbound
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tcpTarget := M.ParseSocksaddr(tcpLn.Addr().String())
	tcpConn, err := ob.DialContext(ctx, "tcp", tcpTarget)
	if err != nil {
		t.Fatalf("DialContext tcp failed: %v", err)
	}
	payload := []byte("hello-tsubasa-tcp-stream!")
	if _, err := tcpConn.Write(payload); err != nil {
		t.Fatalf("tcp write failed: %v", err)
	}
	got := make([]byte, len(payload))
	_ = tcpConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(tcpConn, got); err != nil {
		t.Fatalf("tcp read failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("tcp echo mismatch: got %q, want %q", got, payload)
	}
	_ = tcpConn.Close()

	// 6. Verify connected UDP datagram echo through tsubasa outbound
	udpTarget := M.ParseSocksaddr(udpEcho.LocalAddr().String())
	udpConn, err := ob.DialContext(ctx, "udp", udpTarget)
	if err != nil {
		t.Fatalf("DialContext udp failed: %v", err)
	}
	udpPayload := []byte("hello-tsubasa-udp-datagram!")
	if _, err := udpConn.Write(udpPayload); err != nil {
		t.Fatalf("udp write failed: %v", err)
	}
	udpBuf := make([]byte, 256)
	_ = udpConn.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := udpConn.Read(udpBuf)
	if err != nil {
		t.Fatalf("udp read failed: %v", err)
	}
	if !bytes.Equal(udpBuf[:n], udpPayload) {
		t.Fatalf("udp echo mismatch: got %q, want %q", udpBuf[:n], udpPayload)
	}
	_ = udpConn.Close()

	// 7. Verify ListenPacket (multi-dest PacketConn) UDP echo
	pc, err := ob.ListenPacket(ctx, udpTarget)
	if err != nil {
		t.Fatalf("ListenPacket failed: %v", err)
	}
	pktPayload := []byte("hello-tsubasa-packetconn!")
	if _, err := pc.WriteTo(pktPayload, udpEcho.LocalAddr()); err != nil {
		t.Fatalf("PacketConn WriteTo failed: %v", err)
	}
	_ = pc.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, from, err := pc.ReadFrom(udpBuf)
	if err != nil {
		t.Fatalf("PacketConn ReadFrom failed: %v", err)
	}
	if !bytes.Equal(udpBuf[:n], pktPayload) {
		t.Fatalf("PacketConn echo mismatch: got %q, want %q", udpBuf[:n], pktPayload)
	}
	if from == nil {
		t.Fatalf("PacketConn ReadFrom returned nil addr")
	}
	_ = pc.Close()

	// 8. Verify InterfaceUpdated resets session and subsequent DialContext recovers cleanly
	ob.InterfaceUpdated()
	tcpConn2, err := ob.DialContext(ctx, "tcp", tcpTarget)
	if err != nil {
		t.Fatalf("DialContext tcp after InterfaceUpdated failed: %v", err)
	}
	if _, err := tcpConn2.Write(payload); err != nil {
		t.Fatalf("tcp write after reconnect failed: %v", err)
	}
	got2 := make([]byte, len(payload))
	_ = tcpConn2.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(tcpConn2, got2); err != nil {
		t.Fatalf("tcp read after reconnect failed: %v", err)
	}
	if !bytes.Equal(got2, payload) {
		t.Fatalf("tcp echo after reconnect mismatch: got %q, want %q", got2, payload)
	}
	_ = tcpConn2.Close()
}

func TestTsubasaOutbound3xUIObfsPlainAutoAndLookQUIC(t *testing.T) {
	const password = "awrBQNZx7LsQsWa4"

	tcpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp echo: %v", err)
	}
	defer tcpLn.Close()
	go func() {
		for {
			c, err := tcpLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	tcpTarget := M.ParseSocksaddr(tcpLn.Addr().String())

	cases := []struct {
		name   string
		srvCfg trelay.Config
		obOpts option.TsubasaOutboundOptions
	}{
		{
			name: "obfs=1 fec=1 transport=auto",
			srvCfg: trelay.Config{
				PSK:        deriveTsubasaPSK(password),
				MaxWire:    1452,
				Policy:     tsizing.Auto,
				Obfs:       true,
				ObfsPrefix: "none",
				FEC:        trelay.FECConfig{Enabled: true, MaxGen: 16, HARQ: true},
				Streams:    true,
				Reorder:    true,
			},
			obOpts: option.TsubasaOutboundOptions{
				Password:   password,
				Transport:  "auto",
				Obfs:       true,
				ObfsPrefix: "none",
				FEC:        true,
				TunAddress: "10.9.0.2",
			},
		},
		{
			name: "look=quic sni=www.cisco.com fec=1",
			srvCfg: trelay.Config{
				PSK:     deriveTsubasaPSK(password),
				MaxWire: 1452,
				Policy:  tsizing.Auto,
				Look:    "quic",
				FEC:     trelay.FECConfig{Enabled: true, MaxGen: 16, HARQ: true},
				Streams: true,
				Reorder: true,
			},
			obOpts: option.TsubasaOutboundOptions{
				Password:   password,
				Transport:  "udp",
				Look:       "quic",
				SNI:        "www.cisco.com",
				FEC:        true,
				TunAddress: "10.9.0.2",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srvUDP, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Fatalf("listen tsubasa server: %v", err)
			}
			defer srvUDP.Close()

			dummyUp, _ := net.ResolveUDPAddr("udp", "127.0.0.1:1")
			srv := trelay.NewServer(srvUDP, dummyUp, tc.srvCfg)
			srv.SetTestDialers(
				func(ctx context.Context, addr string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", addr)
				},
				func(ctx context.Context, addr string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "udp", addr)
				},
			)
			srvCtx, srvCancel := context.WithCancel(context.Background())
			defer srvCancel()
			go func() { _ = srv.Run(srvCtx) }()

			opts := tc.obOpts
			opts.ServerOptions = option.ServerOptions{
				Server:     "127.0.0.1",
				ServerPort: uint16(srvUDP.LocalAddr().(*net.UDPAddr).Port),
			}
			ob, err := NewTsubasa(context.Background(), nil, log.NewNOPFactory().Logger(), tc.name, opts)
			if err != nil {
				t.Fatalf("NewTsubasa failed: %v", err)
			}
			defer ob.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			conn, err := ob.DialContext(ctx, "tcp", tcpTarget)
			if err != nil {
				t.Fatalf("DialContext tcp failed: %v", err)
			}
			defer conn.Close()

			msg := []byte("echo-" + tc.name)
			if _, err := conn.Write(msg); err != nil {
				t.Fatalf("write failed: %v", err)
			}
			got := make([]byte, len(msg))
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Fatalf("read failed: %v", err)
			}
			if !bytes.Equal(got, msg) {
				t.Fatalf("echo mismatch: got %q, want %q", got, msg)
			}
		})
	}
}
