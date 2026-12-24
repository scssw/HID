package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/dialer"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/log"
	"github.com/sagernet/sing-box/option"
	tcrypto "github.com/sagernet/sing-box/transport/tsubasa/crypto"
	trelay "github.com/sagernet/sing-box/transport/tsubasa/relay"
	tsizing "github.com/sagernet/sing-box/transport/tsubasa/sizing"
	tstreamconn "github.com/sagernet/sing-box/transport/tsubasa/streamconn"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

var (
	_ adapter.Outbound                = (*Tsubasa)(nil)
	_ adapter.InterfaceUpdateListener = (*Tsubasa)(nil)
)

const (
	tsubasaDefaultMTU        = 1452
	tsubasaDefaultTunMTU     = 1380
	tsubasaDefaultTunAddr    = "10.9.0.2/24"
	tsubasaDefaultKeepalive  = 15 * time.Second
	tsubasaDefaultSendBuffer = 2 << 20 // 2 MiB per stream, safe for mobile low-memory builds
	tsubasaStartTimeout      = 15 * time.Second
	tsubasaIdleTimeout       = 2 * time.Minute
	tsubasaIdleCheckInterval = 30 * time.Second
)

// tsubasaPSKCache memoizes and serializes Argon2id PSK derivation (64 MiB per
// derivation) so subscriptions with many nodes or concurrent URLTest probes do
// not spike memory or re-derive the same password repeatedly.
var tsubasaPSKCache = struct {
	sync.Mutex
	keys map[string][]byte
}{keys: make(map[string][]byte)}

func deriveTsubasaPSK(password string) []byte {
	tsubasaPSKCache.Lock()
	defer tsubasaPSKCache.Unlock()
	if k, ok := tsubasaPSKCache.keys[password]; ok {
		return k
	}
	k := tcrypto.DerivePSK(password)
	tsubasaPSKCache.keys[password] = k
	return k
}

type tsubasaOriginator interface {
	Inject(pkt []byte)
	Run(ctx context.Context)
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
	ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error)
	Close()
}

type tsubasaStreamOpener interface {
	StreamsAvailable() bool
	OpenStream(addr string) (net.Conn, error)
	StreamsOpen() int
}

type tsubasaDatagramOpener interface {
	DatagramsAvailable() bool
	OpenUDP(addr string) (trelay.DatagramFlow, error)
}

type tsubasaWaiter interface {
	Wait()
}

type tsubasaApp struct {
	ns   tsubasaOriginator
	q    chan []byte
	done <-chan struct{}
}

func (a *tsubasaApp) ReadPacket() ([]byte, error) {
	if a.ns == nil {
		select {
		case <-a.done:
			return nil, net.ErrClosed
		case <-time.After(time.Second):
			return nil, trelay.ErrNoPacket
		}
	}
	select {
	case <-a.done:
		return nil, net.ErrClosed
	case p := <-a.q:
		return p, nil
	case <-time.After(time.Second):
		return nil, trelay.ErrNoPacket
	}
}

func (a *tsubasaApp) WritePacket(p []byte) error {
	if a.ns != nil {
		a.ns.Inject(p)
	}
	return nil
}

func (a *tsubasaApp) Close() error { return nil }

type tsubasaSession struct {
	ctx        context.Context
	cancel     context.CancelFunc
	client     trelay.Transport
	streams    tsubasaStreamOpener
	datagrams  tsubasaDatagramOpener
	originator tsubasaOriginator
	app        *tsubasaApp

	activeConns atomic.Int64
	lastActive  atomic.Int64
	closeOnce   sync.Once
}

func (s *tsubasaSession) touch() {
	s.lastActive.Store(time.Now().UnixNano())
}

func (s *tsubasaSession) close() {
	s.closeOnce.Do(func() {
		s.cancel()
		if s.originator != nil {
			s.originator.Close()
		}
		if w, ok := s.client.(tsubasaWaiter); ok {
			w.Wait()
		}
	})
}

type tsubasaStartState struct {
	done chan struct{}
	sess *tsubasaSession
	err  error
}

type Tsubasa struct {
	myOutboundAdapter
	ctx        context.Context
	dialer     N.Dialer
	serverAddr M.Socksaddr
	options    option.TsubasaOutboundOptions

	transport  string
	obfs       bool
	obfsPrefix string
	look       string
	sni        string
	mtu        int
	tunMTU     int
	tunAddr    netip.Addr
	inner      []netip.Prefix
	paths      int
	keepalive  time.Duration
	maxRate    int64

	mu       sync.Mutex
	sess     *tsubasaSession
	starting *tsubasaStartState
	closed   bool
}

func NewTsubasa(ctx context.Context, router adapter.Router, logger log.ContextLogger, tag string, options option.TsubasaOutboundOptions) (*Tsubasa, error) {
	if options.Password == "" {
		return nil, E.New("tsubasa: password is required")
	}
	if !options.ServerOptions.Build().IsValid() {
		return nil, E.New("tsubasa: server and server_port are required")
	}

	transport := strings.ToLower(strings.TrimSpace(options.Transport))
	switch transport {
	case "", "udp":
		transport = "udp"
	case "tcp":
	case "faketcp", "fake-tcp":
		transport = "faketcp"
	case "auto", "faketcp-auto", "fake-tcp-auto":
		transport = "auto"
	default:
		return nil, E.New("tsubasa: unsupported transport: ", options.Transport)
	}
	if options.Via != "" && transport == "tcp" {
		return nil, E.New("tsubasa: via relay chain is not supported over transport=tcp")
	}

	obfsPrefix := strings.ToLower(strings.TrimSpace(options.ObfsPrefix))
	switch obfsPrefix {
	case "", "none", "plain":
		if obfsPrefix == "plain" {
			obfsPrefix = "none"
		}
	case "tls":
	default:
		return nil, E.New("tsubasa: invalid obfs_prefix: ", options.ObfsPrefix)
	}
	obfs := options.Obfs || obfsPrefix == "tls"

	look := strings.ToLower(strings.TrimSpace(options.Look))
	if look == "none" || look == "0" || look == "false" || look == "off" {
		look = ""
	}
	switch look {
	case "":
	case "quic":
		if options.SNI == "" {
			return nil, E.New("tsubasa: look=quic requires sni")
		}
		if transport != "udp" && transport != "auto" {
			return nil, E.New("tsubasa: look=quic requires udp or auto transport")
		}
		obfs = false
		obfsPrefix = ""
	case "tls":
		if options.SNI == "" {
			return nil, E.New("tsubasa: look=tls requires sni")
		}
		if transport != "tcp" && transport != "faketcp" && transport != "auto" {
			return nil, E.New("tsubasa: look=tls requires tcp, faketcp, or auto transport")
		}
		obfs = false
		obfsPrefix = ""
	default:
		return nil, E.New("tsubasa: invalid look: ", options.Look)
	}

	var maxRate int64
	if mr := strings.TrimSpace(options.MaxRate); mr != "" {
		parsedRate, err := trelay.ParseRate(mr)
		if err != nil {
			return nil, E.Cause(err, "tsubasa: invalid max_rate")
		}
		maxRate = parsedRate
	}

	mtu := options.MTU
	if mtu <= 0 {
		mtu = tsubasaDefaultMTU
	}
	tunMTU := tsubasaDefaultTunMTU
	if options.Via != "" {
		_, tunMTU = trelay.CarriedSizes(mtu)
	}

	tunAddr, inner, err := parseTsubasaInnerAddrs(options.TunAddress)
	if err != nil {
		return nil, err
	}

	paths := options.Paths
	if paths <= 0 {
		paths = 1
	}
	keepalive := time.Duration(options.Keepalive)
	if keepalive <= 0 {
		keepalive = tsubasaDefaultKeepalive
	}

	// Allow kernel/path UDP fragmentation by default (tsubasa manages its own
	// PMTU discovery and sizing window).
	options.UDPFragmentDefault = true
	outboundDialer, err := dialer.New(router, options.DialerOptions)
	if err != nil {
		return nil, err
	}

	return &Tsubasa{
		myOutboundAdapter: myOutboundAdapter{
			protocol:     C.TypeTsubasa,
			network:      options.Network.Build(),
			router:       router,
			logger:       logger,
			tag:          tag,
			dependencies: withDialerDependency(options.DialerOptions),
		},
		ctx:        ctx,
		dialer:     outboundDialer,
		serverAddr: options.ServerOptions.Build(),
		options:    options,
		transport:  transport,
		obfs:       obfs,
		obfsPrefix: obfsPrefix,
		look:       look,
		sni:        options.SNI,
		mtu:        mtu,
		tunMTU:     tunMTU,
		tunAddr:    tunAddr,
		inner:      inner,
		paths:      paths,
		keepalive:  keepalive,
		maxRate:    maxRate,
	}, nil
}

// parseTsubasaInnerAddrs parses comma-separated IPv4/IPv6 addresses or CIDRs
// (including "none", dual-stack "10.9.0.5/24,fd09::5/64", or a -multi network
// prefix like "10.9.0.0/24") into the fallback IPv4 address for gVisor and the
// inner prefix list advertised to a tsubasa 310+ multi-client server.
func parseTsubasaInnerAddrs(raw string) (netip.Addr, []netip.Prefix, error) {
	fallback := netip.MustParsePrefix(tsubasaDefaultTunAddr).Addr()
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "none") {
		return fallback, nil, nil
	}
	var inner []netip.Prefix
	var v4 netip.Addr
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" || strings.EqualFold(part, "none") {
			continue
		}
		var pfx netip.Prefix
		if p, err := netip.ParsePrefix(part); err == nil {
			addr := p.Addr().Unmap()
			bits := p.Bits()
			// tsubasa-tun -multi -link emits the network address (e.g. 10.9.0.0/24)
			// expecting the client to pick a host address inside the subnet.
			if addr.Is4() && bits <= 30 && addr == p.Masked().Addr() {
				addr = addr.Next().Next() // .2 (server usually holds .1)
			} else if addr.Is6() && bits <= 126 && addr == p.Masked().Addr() {
				addr = addr.Next().Next()
			}
			pfx = netip.PrefixFrom(addr, bits)
		} else if a, err := netip.ParseAddr(part); err == nil {
			a = a.Unmap()
			if a.Is4() {
				pfx = netip.PrefixFrom(a, 24)
			} else {
				pfx = netip.PrefixFrom(a, 64)
			}
		} else {
			return netip.Addr{}, nil, E.Cause(err, "tsubasa: invalid tun_address: ", part)
		}
		inner = append(inner, pfx)
		if !v4.IsValid() && pfx.Addr().Is4() {
			v4 = pfx.Addr()
		}
	}
	if !v4.IsValid() {
		v4 = fallback
	}
	return v4, inner, nil
}

func (h *Tsubasa) relayTransport() string {
	switch h.transport {
	case "faketcp":
		return "faketcp"
	case "auto", "faketcp-auto":
		return "auto"
	default:
		return "udp"
	}
}

func (h *Tsubasa) resolveServerUDP(ctx context.Context) (*net.UDPAddr, error) {
	if h.serverAddr.IsIP() {
		return &net.UDPAddr{
			IP:   h.serverAddr.Addr.AsSlice(),
			Port: int(h.serverAddr.Port),
		}, nil
	}
	var ips []netip.Addr
	var err error
	if h.router != nil {
		ips, err = h.router.LookupDefault(ctx, h.serverAddr.Fqdn)
	} else {
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", h.serverAddr.Fqdn)
	}
	if err != nil {
		return nil, fmt.Errorf("tsubasa: resolve %s: %w", h.serverAddr.Fqdn, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("tsubasa: resolve %s: no addresses", h.serverAddr.Fqdn)
	}
	chosen := ips[0].Unmap()
	for _, ip := range ips {
		if u := ip.Unmap(); u.Is4() {
			chosen = u
			break
		}
	}
	return &net.UDPAddr{
		IP:   chosen.AsSlice(),
		Port: int(h.serverAddr.Port),
	}, nil
}

func (h *Tsubasa) buildRelayConfig(sessCtx context.Context) (trelay.Config, string, []byte) {
	psk := deriveTsubasaPSK(h.options.Password)
	cfg := trelay.Config{
		PSK:              psk,
		MaxWire:          h.mtu,
		MaxRate:          h.maxRate,
		Policy:           tsizing.Auto,
		Calibrate:        true,
		FEC:              trelay.FECConfig{Enabled: h.options.FEC, MaxGen: 16, HARQ: true},
		CC:               h.options.CC,
		Measure:          h.options.CC,
		Obfs:             h.obfs,
		ObfsPrefix:       h.obfsPrefix,
		Look:             h.look,
		Inner:            h.inner,
		Reorder:          true,
		ReorderDepth:     h.options.ReorderDepth,
		ReorderHold:      time.Duration(h.options.ReorderHold),
		Paths:            h.paths,
		Hop:              time.Duration(h.options.Hop),
		Transport:        h.relayTransport(),
		ConnWindow:       h.options.ConnWindow,
		StreamWindow:     h.options.StreamWindow,
		StreamSendBuffer: tsubasaDefaultSendBuffer,
		DialUDP: func(addr *net.UDPAddr) (net.Conn, error) {
			return h.dialer.DialContext(sessCtx, N.NetworkUDP, M.SocksaddrFromNet(addr))
		},
	}
	cfg.Calib.DiscoverMTU = true

	tcpSNI := h.sni
	if h.look != "" {
		cfg.LookName = h.sni
		cfg.Obfs = false
		tcpSNI = ""
	}

	var viaPSK []byte
	if h.options.Via != "" {
		viaPSK = deriveTsubasaPSK(h.options.Via)
	}
	return cfg, tcpSNI, viaPSK
}

func (h *Tsubasa) startSession(parentCtx context.Context) (*tsubasaSession, error) {
	sessCtx, sessCancel := context.WithCancel(parentCtx)
	ok := false
	defer func() {
		if !ok {
			sessCancel()
		}
	}()

	cfg, tcpSNI, viaPSK := h.buildRelayConfig(sessCtx)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	q := make(chan []byte, 512)
	dnsResolver := netip.MustParseAddr("1.1.1.1")
	ns, err := newTsubasaOriginator(uint32(h.tunMTU), h.tunAddr, dnsResolver, func(p []byte) error {
		select {
		case q <- append([]byte(nil), p...):
		default:
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ok && ns != nil {
			ns.Close()
		}
	}()
	if ns != nil {
		go ns.Run(sessCtx)
	}
	app := &tsubasaApp{ns: ns, q: q, done: sessCtx.Done()}

	var client trelay.Transport
	if h.transport == "tcp" {
		var tlsConf *tls.Config
		if tcpSNI != "" {
			tlsConf = tstreamconn.ClientTLSConfig(tcpSNI, h.options.Insecure)
		}
		tcpDial := func(ctx context.Context) (net.Conn, error) {
			c, derr := h.dialer.DialContext(ctx, N.NetworkTCP, h.serverAddr)
			if derr != nil {
				return nil, derr
			}
			if tlsConf == nil {
				return c, nil
			}
			tc := tls.Client(c, tlsConf)
			if herr := tc.HandshakeContext(ctx); herr != nil {
				_ = c.Close()
				return nil, herr
			}
			return tc, nil
		}
		client = trelay.NewStreamPacketClient(app, tcpDial, cfg)
	} else {
		resolveCtx, resolveCancel := context.WithTimeout(sessCtx, 10*time.Second)
		udpAddr, rerr := h.resolveServerUDP(resolveCtx)
		resolveCancel()
		if rerr != nil {
			return nil, rerr
		}
		if viaPSK != nil {
			hop, inner := cfg, cfg
			hop.PSK = viaPSK
			inner.MaxWire, _ = trelay.CarriedSizes(cfg.MaxWire)
			client = trelay.NewCarriedClientVia(app, []*net.UDPAddr{udpAddr}, hop, inner, h.keepalive)
		} else {
			client = trelay.NewPacketClient(app, []*net.UDPAddr{udpAddr}, cfg, h.keepalive)
		}
	}

	startErrCh := make(chan error, 1)
	go func() {
		startErrCh <- client.Start(sessCtx)
	}()

	timer := time.NewTimer(tsubasaStartTimeout)
	defer timer.Stop()

	select {
	case err := <-startErrCh:
		if err != nil {
			if w, isWaiter := client.(tsubasaWaiter); isWaiter {
				w.Wait()
			}
			return nil, err
		}
	case <-timer.C:
		sessCancel()
		<-startErrCh
		if w, isWaiter := client.(tsubasaWaiter); isWaiter {
			w.Wait()
		}
		return nil, fmt.Errorf("tsubasa: handshake timeout after %v", tsubasaStartTimeout)
	case <-sessCtx.Done():
		<-startErrCh
		if w, isWaiter := client.(tsubasaWaiter); isWaiter {
			w.Wait()
		}
		return nil, sessCtx.Err()
	}

	sess := &tsubasaSession{
		ctx:        sessCtx,
		cancel:     sessCancel,
		client:     client,
		originator: ns,
		app:        app,
	}
	if so, hasStreams := client.(tsubasaStreamOpener); hasStreams {
		sess.streams = so
	}
	if do, hasDatagrams := client.(tsubasaDatagramOpener); hasDatagrams {
		sess.datagrams = do
	}
	sess.touch()
	ok = true

	go h.watchIdle(sess)
	return sess, nil
}

func (h *Tsubasa) watchIdle(sess *tsubasaSession) {
	ticker := time.NewTicker(tsubasaIdleCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-sess.ctx.Done():
			return
		case <-ticker.C:
			if sess.activeConns.Load() > 0 {
				sess.touch()
				continue
			}
			if sess.streams != nil && sess.streams.StreamsOpen() > 0 {
				sess.touch()
				continue
			}
			if time.Since(time.Unix(0, sess.lastActive.Load())) >= tsubasaIdleTimeout {
				h.dropSession(sess)
				return
			}
		}
	}
}

func (h *Tsubasa) dropSession(target *tsubasaSession) {
	h.mu.Lock()
	if h.sess == target {
		h.sess = nil
	}
	h.mu.Unlock()
	if target != nil {
		target.close()
	}
}

func (h *Tsubasa) ensureSession(ctx context.Context) (*tsubasaSession, error) {
	for {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return nil, os.ErrClosed
		}
		if h.sess != nil {
			sess := h.sess
			sess.touch()
			h.mu.Unlock()
			return sess, nil
		}
		st := h.starting
		if st == nil {
			st = &tsubasaStartState{done: make(chan struct{})}
			h.starting = st
			go func() {
				sess, err := h.startSession(h.ctx)
				h.mu.Lock()
				if h.closed {
					if sess != nil {
						go sess.close()
					}
					st.err = os.ErrClosed
				} else if err != nil {
					st.err = err
				} else {
					h.sess = sess
					st.sess = sess
				}
				if h.starting == st {
					h.starting = nil
				}
				close(st.done)
				h.mu.Unlock()
			}()
		}
		h.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.done:
			if st.err != nil {
				return nil, st.err
			}
			if st.sess != nil {
				st.sess.touch()
				return st.sess, nil
			}
		}
	}
}

func (h *Tsubasa) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	ctx, metadata := adapter.AppendContext(ctx)
	metadata.Outbound = h.tag
	metadata.Destination = destination

	sess, err := h.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	sess.touch()

	addr := destination.String()
	switch N.NetworkName(network) {
	case N.NetworkTCP:
		h.logger.InfoContext(ctx, "outbound connection to ", destination)
		if !h.options.DisableStreams && sess.streams != nil && sess.streams.StreamsAvailable() {
			conn, serr := sess.streams.OpenStream(addr)
			if serr == nil {
				return newTsubasaTrackedConn(conn, sess), nil
			}
			if !errors.Is(serr, trelay.ErrNoStreams) {
				return nil, serr
			}
		}
		if sess.originator != nil {
			conn, oerr := sess.originator.DialContext(ctx, "tcp", addr)
			if oerr != nil {
				return nil, oerr
			}
			return newTsubasaTrackedConn(conn, sess), nil
		}
		return nil, trelay.ErrNoStreams

	case N.NetworkUDP:
		h.logger.InfoContext(ctx, "outbound packet connection to ", destination)
		if sess.datagrams != nil && sess.datagrams.DatagramsAvailable() {
			flow, derr := sess.datagrams.OpenUDP(addr)
			if derr == nil {
				return newTsubasaTrackedConn(&tsubasaDatagramConn{f: flow, remote: destination}, sess), nil
			}
			if !errors.Is(derr, trelay.ErrNoStreams) {
				return nil, derr
			}
		}
		if sess.originator != nil {
			conn, oerr := sess.originator.DialContext(ctx, "udp", addr)
			if oerr != nil {
				return nil, oerr
			}
			return newTsubasaTrackedConn(conn, sess), nil
		}
		return nil, trelay.ErrNoStreams

	default:
		return nil, E.Extend(N.ErrUnknownNetwork, network)
	}
}

func (h *Tsubasa) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	ctx, metadata := adapter.AppendContext(ctx)
	metadata.Outbound = h.tag
	metadata.Destination = destination
	h.logger.InfoContext(ctx, "outbound packet connection to ", destination)

	sess, err := h.ensureSession(ctx)
	if err != nil {
		return nil, err
	}
	sess.touch()

	if sess.datagrams != nil && sess.datagrams.DatagramsAvailable() {
		return newTsubasaPacketConn(sess), nil
	}
	if sess.originator != nil {
		pc, oerr := sess.originator.ListenPacket(ctx, destination)
		if oerr != nil {
			return nil, oerr
		}
		return newTsubasaTrackedPacketConn(pc, sess), nil
	}
	return nil, trelay.ErrNoStreams
}

func (h *Tsubasa) NewConnection(ctx context.Context, conn net.Conn, metadata adapter.InboundContext) error {
	return NewConnection(ctx, h, conn, metadata)
}

func (h *Tsubasa) NewPacketConnection(ctx context.Context, conn N.PacketConn, metadata adapter.InboundContext) error {
	return NewPacketConnection(ctx, h, conn, metadata)
}

func (h *Tsubasa) InterfaceUpdated() {
	h.mu.Lock()
	sess := h.sess
	h.sess = nil
	h.mu.Unlock()
	if sess != nil {
		go sess.close()
	}
}

func (h *Tsubasa) Close() error {
	h.mu.Lock()
	h.closed = true
	sess := h.sess
	h.sess = nil
	h.mu.Unlock()
	if sess != nil {
		sess.close()
	}
	return nil
}

// --- Connection activity tracking & UDP adapters ---

type tsubasaTrackedConn struct {
	net.Conn
	sess      *tsubasaSession
	closeOnce sync.Once
}

func newTsubasaTrackedConn(c net.Conn, sess *tsubasaSession) *tsubasaTrackedConn {
	sess.activeConns.Add(1)
	sess.touch()
	return &tsubasaTrackedConn{Conn: c, sess: sess}
}

func (c *tsubasaTrackedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.sess.touch()
	}
	return n, err
}

func (c *tsubasaTrackedConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.sess.touch()
	}
	return n, err
}

func (c *tsubasaTrackedConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.sess.activeConns.Add(-1)
		c.sess.touch()
		err = c.Conn.Close()
	})
	return err
}

func (c *tsubasaTrackedConn) Upstream() any {
	return c.Conn
}

type tsubasaTrackedPacketConn struct {
	net.PacketConn
	sess      *tsubasaSession
	closeOnce sync.Once
}

func newTsubasaTrackedPacketConn(pc net.PacketConn, sess *tsubasaSession) *tsubasaTrackedPacketConn {
	sess.activeConns.Add(1)
	sess.touch()
	return &tsubasaTrackedPacketConn{PacketConn: pc, sess: sess}
}

func (c *tsubasaTrackedPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, addr, err := c.PacketConn.ReadFrom(p)
	if n > 0 {
		c.sess.touch()
	}
	return n, addr, err
}

func (c *tsubasaTrackedPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(p, addr)
	if n > 0 {
		c.sess.touch()
	}
	return n, err
}

func (c *tsubasaTrackedPacketConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.sess.activeConns.Add(-1)
		c.sess.touch()
		err = c.PacketConn.Close()
	})
	return err
}

type tsubasaDatagramConn struct {
	f      trelay.DatagramFlow
	remote M.Socksaddr
}

func (c *tsubasaDatagramConn) Read(p []byte) (int, error) {
	b, err := c.f.ReadDatagram()
	if err != nil {
		return 0, err
	}
	return copy(p, b), nil
}

func (c *tsubasaDatagramConn) Write(p []byte) (int, error) {
	if err := c.f.SendDatagram(p); err != nil && !errors.Is(err, trelay.ErrDatagramTooLarge) {
		return 0, err
	}
	return len(p), nil
}

func (c *tsubasaDatagramConn) Close() error                       { return c.f.Close() }
func (c *tsubasaDatagramConn) LocalAddr() net.Addr                { return M.Socksaddr{} }
func (c *tsubasaDatagramConn) RemoteAddr() net.Addr               { return c.remote }
func (c *tsubasaDatagramConn) SetDeadline(t time.Time) error      { return c.f.SetReadDeadline(t) }
func (c *tsubasaDatagramConn) SetReadDeadline(t time.Time) error  { return c.f.SetReadDeadline(t) }
func (c *tsubasaDatagramConn) SetWriteDeadline(_ time.Time) error { return nil }

type tsubasaUDPPkt struct {
	data []byte
	addr net.Addr
}

// tsubasaPacketConn implements net.PacketConn by multiplexing per-destination
// tsubasa UDP DatagramFlows onto a single PacketConn.
type tsubasaPacketConn struct {
	sess *tsubasaSession

	mu       sync.Mutex
	flows    map[string]trelay.DatagramFlow
	closed   bool
	deadline time.Time
	wakeCh   chan struct{}

	inbox     chan tsubasaUDPPkt
	done      chan struct{}
	closeOnce sync.Once
}

func newTsubasaPacketConn(sess *tsubasaSession) *tsubasaPacketConn {
	sess.activeConns.Add(1)
	sess.touch()
	return &tsubasaPacketConn{
		sess:   sess,
		flows:  make(map[string]trelay.DatagramFlow),
		wakeCh: make(chan struct{}, 1),
		inbox:  make(chan tsubasaUDPPkt, 128),
		done:   make(chan struct{}),
	}
}

func (c *tsubasaPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		c.mu.Lock()
		dl := c.deadline
		c.mu.Unlock()

		var timer *time.Timer
		var timeoutCh <-chan time.Time
		if !dl.IsZero() {
			wait := time.Until(dl)
			if wait <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(wait)
			timeoutCh = timer.C
		}

		select {
		case pkt := <-c.inbox:
			if timer != nil {
				timer.Stop()
			}
			c.sess.touch()
			return copy(p, pkt.data), pkt.addr, nil
		case <-c.done:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case <-timeoutCh:
			return 0, nil, os.ErrDeadlineExceeded
		case <-c.wakeCh:
			if timer != nil {
				timer.Stop()
			}
		}
	}
}

func (c *tsubasaPacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	dest := M.SocksaddrFromNet(addr)
	if !dest.IsValid() {
		return 0, E.New("tsubasa: invalid UDP destination address")
	}
	key := dest.String()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return 0, net.ErrClosed
	}
	flow, ok := c.flows[key]
	c.mu.Unlock()

	if !ok {
		newFlow, err := c.sess.datagrams.OpenUDP(key)
		if err != nil {
			return 0, err
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			_ = newFlow.Close()
			return 0, net.ErrClosed
		}
		if existing, exists := c.flows[key]; exists {
			c.mu.Unlock()
			_ = newFlow.Close()
			flow = existing
		} else {
			c.flows[key] = newFlow
			flow = newFlow
			c.mu.Unlock()
			go c.pumpFlow(key, dest, newFlow)
		}
	}

	c.sess.touch()
	if err := flow.SendDatagram(p); err != nil && !errors.Is(err, trelay.ErrDatagramTooLarge) {
		return 0, err
	}
	return len(p), nil
}

func (c *tsubasaPacketConn) pumpFlow(key string, remote M.Socksaddr, flow trelay.DatagramFlow) {
	var remoteAddr net.Addr = remote
	if remote.IsIP() {
		remoteAddr = remote.UDPAddr()
	}
	for {
		b, err := flow.ReadDatagram()
		if err != nil {
			c.mu.Lock()
			if c.flows[key] == flow {
				delete(c.flows, key)
			}
			c.mu.Unlock()
			_ = flow.Close()
			return
		}
		pkt := tsubasaUDPPkt{data: append([]byte(nil), b...), addr: remoteAddr}
		select {
		case c.inbox <- pkt:
		case <-c.done:
			return
		default:
			// Drop oldest-style overflow rather than stalling the stream reader.
		}
	}
}

func (c *tsubasaPacketConn) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		flows := make([]trelay.DatagramFlow, 0, len(c.flows))
		for k, f := range c.flows {
			flows = append(flows, f)
			delete(c.flows, k)
		}
		c.mu.Unlock()
		close(c.done)
		for _, f := range flows {
			_ = f.Close()
		}
		c.sess.activeConns.Add(-1)
		c.sess.touch()
	})
	return nil
}

func (c *tsubasaPacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4zero, Port: 0}
}

func (c *tsubasaPacketConn) SetDeadline(t time.Time) error {
	return c.SetReadDeadline(t)
}

func (c *tsubasaPacketConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
	return nil
}

func (c *tsubasaPacketConn) SetWriteDeadline(_ time.Time) error {
	return nil
}
