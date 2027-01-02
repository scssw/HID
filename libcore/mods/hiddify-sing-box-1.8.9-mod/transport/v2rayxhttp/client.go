package v2rayxhttp

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofrs/uuid/v5"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/tls"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/baderror"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"golang.org/x/net/http2"
)

var _ adapter.V2RayClientTransport = (*Client)(nil)

const (
	defaultUserAgent        = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultMaxEachPostBytes = 1000000
	defaultPaddingMinBytes  = 100
	defaultPaddingMaxBytes  = 1000
	defaultMaxH2Conns       = 24
	defaultUploadBufSize    = 256 * 1024
)

type Client struct {
	ctx                context.Context
	dialer             N.Dialer
	serverAddr         M.Socksaddr
	tlsConfig          tls.Config
	h1Transport        *http.Transport
	h2Pool             *h2ConnPool
	http2              bool
	baseURL            url.URL
	host               string
	mode               string
	headers            http.Header
	paddingMin         int
	paddingMax         int
	noGRPCHeader       bool
	scMaxEachPostBytes int
}

func NewClient(
	ctx context.Context,
	dialer N.Dialer,
	serverAddr M.Socksaddr,
	options option.V2RayXHTTPOptions,
	tlsConfig tls.Config,
) (adapter.V2RayClientTransport, error) {
	useHTTP2 := tlsConfig != nil

	var h1Transport *http.Transport
	var h2Pool *h2ConnPool

	if !useHTTP2 {
		h1Transport = &http.Transport{
			DisableCompression: true,
			MaxIdleConnsPerHost: defaultMaxH2Conns,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, M.ParseSocksaddr(addr))
			},
			IdleConnTimeout: time.Duration(options.IdleTimeout),
		}
	} else {
		if len(tlsConfig.NextProtos()) == 0 {
			tlsConfig.SetNextProtos([]string{http2.NextProtoTLS})
		}
		idleTimeout := time.Duration(options.IdleTimeout)
		if idleTimeout <= 0 {
			idleTimeout = 30 * time.Second
		}
		pingTimeout := time.Duration(options.PingTimeout)
		if pingTimeout <= 0 {
			pingTimeout = 15 * time.Second
		}
		h2Transport := &http2.Transport{
			DisableCompression: true,
			MaxReadFrameSize:   64 * 1024, // 64 KiB balanced throughput & low latency
			ReadIdleTimeout:    idleTimeout,
			PingTimeout:        pingTimeout,
		}
		h2Pool = newH2ConnPool(dialer, serverAddr, tlsConfig, h2Transport, defaultMaxH2Conns)
	}

	rawPath := options.Path
	pathPart := rawPath
	rawQuery := ""
	if idx := strings.IndexByte(rawPath, '?'); idx >= 0 {
		pathPart = rawPath[:idx]
		rawQuery = rawPath[idx+1:]
	}
	if pathPart == "" || pathPart[0] != '/' {
		pathPart = "/" + pathPart
	}
	if pathPart[len(pathPart)-1] != '/' {
		pathPart = pathPart + "/"
	}

	host := strings.TrimSpace(options.Host)
	headers := options.Headers.Build()
	if h := headers.Get("Host"); h != "" {
		headers.Del("Host")
		if host == "" {
			host = h
		}
	}
	if host == "" && tlsConfig != nil {
		host = tlsConfig.ServerName()
	}
	if host == "" {
		host = serverAddr.AddrString()
	}
	if headers.Get("User-Agent") == "" {
		headers.Set("User-Agent", defaultUserAgent)
	}

	scheme := "http"
	if useHTTP2 {
		scheme = "https"
	}
	baseURL := url.URL{
		Scheme:   scheme,
		Host:     serverAddr.String(),
		Path:     pathPart,
		RawQuery: rawQuery,
	}

	mode := strings.ToLower(strings.TrimSpace(options.Mode))
	switch mode {
	case "", "auto":
		if useHTTP2 {
			mode = "stream-one"
		} else {
			mode = "packet-up"
		}
	case "stream-one", "stream-up", "packet-up":
	default:
		return nil, E.New("unsupported xhttp mode: ", mode)
	}

	padMin, padMax := parsePaddingRange(options.XPaddingBytes)
	maxPost := options.ScMaxEachPostBytes
	if maxPost <= 0 {
		maxPost = defaultMaxEachPostBytes
	}

	return &Client{
		ctx:                ctx,
		dialer:             dialer,
		serverAddr:         serverAddr,
		tlsConfig:          tlsConfig,
		h1Transport:        h1Transport,
		h2Pool:             h2Pool,
		http2:              useHTTP2,
		baseURL:            baseURL,
		host:               host,
		mode:               mode,
		headers:            headers,
		paddingMin:         padMin,
		paddingMax:         padMax,
		noGRPCHeader:       options.NoGRPCHeader,
		scMaxEachPostBytes: maxPost,
	}, nil
}

// h2ConnPool maintains up to maxConns independent HTTP/2 connections so
// concurrent streams (downloads, speedtests, browsing, pings) do not suffer
// TCP Head-of-Line blocking on a single shared connection, while idle
// connections are reused for 0-RTT stream setup.
type h2ConnEntry struct {
	cc       *http2.ClientConn
	inFlight atomic.Int32
}

type h2ConnPool struct {
	dialer     N.Dialer
	serverAddr M.Socksaddr
	tlsConfig  tls.Config
	transport  *http2.Transport
	maxConns   int

	mu      sync.Mutex
	entries []*h2ConnEntry
	closed  bool
}

func newH2ConnPool(
	dialer N.Dialer,
	serverAddr M.Socksaddr,
	tlsConfig tls.Config,
	transport *http2.Transport,
	maxConns int,
) *h2ConnPool {
	return &h2ConnPool{
		dialer:     dialer,
		serverAddr: serverAddr,
		tlsConfig:  tlsConfig,
		transport:  transport,
		maxConns:   maxConns,
	}
}

func (p *h2ConnPool) acquire(ctx context.Context) (*h2ConnEntry, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, net.ErrClosed
	}

	// Prune closed connections and look for an idle, reusable H2 connection.
	alive := p.entries[:0]
	var idleEntry *h2ConnEntry
	var leastLoaded *h2ConnEntry
	leastCount := int32(1<<30 - 1)

	for _, entry := range p.entries {
		st := entry.cc.State()
		if st.Closed || st.Closing {
			continue
		}
		alive = append(alive, entry)
		if !entry.cc.CanTakeNewRequest() {
			continue
		}
		active := entry.inFlight.Load() + int32(st.StreamsActive)
		if active == 0 && idleEntry == nil {
			idleEntry = entry
		}
		if active < leastCount {
			leastCount = active
			leastLoaded = entry
		}
	}
	p.entries = alive

	if idleEntry != nil {
		idleEntry.inFlight.Add(1)
		p.mu.Unlock()
		return idleEntry, nil
	}

	canDialNew := len(p.entries) < p.maxConns
	if !canDialNew && leastLoaded != nil {
		leastLoaded.inFlight.Add(1)
		p.mu.Unlock()
		return leastLoaded, nil
	}
	p.mu.Unlock()

	// Dial a fresh independent TCP + TLS/Reality + H2 connection so concurrent
	// transfers get their own TCP congestion window and zero HoL blocking.
	tlsConn, err := tls.DialHandshake(ctx, p.dialer, p.serverAddr, p.tlsConfig)
	if err != nil {
		return nil, err
	}
	cc, err := p.transport.NewClientConn(tlsConn)
	if err != nil {
		_ = tlsConn.Close()
		return nil, err
	}

	entry := &h2ConnEntry{cc: cc}
	entry.inFlight.Store(1)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = cc.Close()
		return nil, net.ErrClosed
	}
	p.entries = append(p.entries, entry)
	p.mu.Unlock()
	return entry, nil
}

func (p *h2ConnPool) roundTrip(dialCtx context.Context, req *http.Request) (*http.Response, error) {
	entry, err := p.acquire(dialCtx)
	if err != nil {
		return nil, err
	}
	resp, err := entry.cc.RoundTrip(req)
	entry.inFlight.Add(-1)
	if err != nil {
		if !entry.cc.CanTakeNewRequest() {
			p.remove(entry)
		}
		return nil, err
	}
	return resp, nil
}

func (p *h2ConnPool) remove(target *h2ConnEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, e := range p.entries {
		if e == target {
			p.entries = append(p.entries[:i], p.entries[i+1:]...)
			break
		}
	}
}

func (p *h2ConnPool) closeAll() {
	p.mu.Lock()
	p.closed = true
	entries := p.entries
	p.entries = nil
	p.mu.Unlock()

	for _, e := range entries {
		_ = e.cc.Close()
	}
}

func (c *Client) doRoundTrip(dialCtx context.Context, req *http.Request) (*http.Response, error) {
	if c.http2 && c.h2Pool != nil {
		return c.h2Pool.roundTrip(dialCtx, req)
	}
	return c.h1Transport.RoundTrip(req)
}

func parsePaddingRange(spec string) (int, int) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return defaultPaddingMinBytes, defaultPaddingMaxBytes
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) == 1 {
		v, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err == nil && v >= 0 {
			return v, v
		}
		return defaultPaddingMinBytes, defaultPaddingMaxBytes
	}
	minV, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	maxV, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || minV < 0 || maxV < 0 {
		return defaultPaddingMinBytes, defaultPaddingMaxBytes
	}
	if minV > maxV {
		minV, maxV = maxV, minV
	}
	return minV, maxV
}

func (c *Client) makePadding() string {
	if c.paddingMax <= 0 {
		return ""
	}
	n := c.paddingMin
	if c.paddingMax > c.paddingMin {
		n += rand.Intn(c.paddingMax - c.paddingMin + 1)
	}
	if n <= 0 {
		return ""
	}
	return strings.Repeat("X", n)
}

func (c *Client) buildHeaders(reqURL *url.URL, isStreamPost bool) http.Header {
	hdr := c.headers.Clone()
	if isStreamPost && !c.noGRPCHeader && hdr.Get("Content-Type") == "" {
		hdr.Set("Content-Type", "application/grpc")
	}
	if pad := c.makePadding(); pad != "" && hdr.Get("Referer") == "" {
		refURL := *reqURL
		refURL.Host = c.host
		q := refURL.Query()
		q.Set("x_padding", pad)
		refURL.RawQuery = q.Encode()
		hdr.Set("Referer", refURL.String())
	}
	return hdr
}

func (c *Client) DialContext(ctx context.Context) (net.Conn, error) {
	switch c.mode {
	case "stream-one":
		return c.dialStreamOne(ctx)
	case "stream-up":
		return c.dialStreamUp(ctx)
	case "packet-up":
		return c.dialPacketUp(ctx)
	default:
		return c.dialStreamOne(ctx)
	}
}

func (c *Client) dialStreamOne(dialCtx context.Context) (net.Conn, error) {
	uploadPipe := newBufferedPipe(defaultUploadBufSize)
	streamCtx, streamCancel := context.WithCancel(c.ctx)

	reqURL := c.baseURL
	request := &http.Request{
		Method: http.MethodPost,
		Body:   uploadPipe,
		URL:    &reqURL,
		Header: c.buildHeaders(&reqURL, true),
		Host:   c.host,
	}
	request = request.WithContext(streamCtx)

	conn := newXHTTPConn(uploadPipe, streamCancel)
	go func() {
		response, err := c.doRoundTrip(dialCtx, request)
		if err != nil {
			uploadPipe.CloseWithError(err)
			conn.setup(nil, err)
			return
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			statusErr := E.New("v2ray-xhttp: unexpected status: ", response.Status)
			uploadPipe.CloseWithError(statusErr)
			conn.setup(nil, statusErr)
			return
		}
		conn.setup(response.Body, nil)
	}()
	return conn, nil
}

func (c *Client) dialStreamUp(dialCtx context.Context) (net.Conn, error) {
	sessionID := uuid.Must(uuid.NewV4()).String()
	uploadPipe := newBufferedPipe(defaultUploadBufSize)
	streamCtx, streamCancel := context.WithCancel(c.ctx)

	downURL := c.baseURL
	downURL.Path = c.baseURL.Path + sessionID
	downReq := &http.Request{
		Method: http.MethodGet,
		URL:    &downURL,
		Header: c.buildHeaders(&downURL, false),
		Host:   c.host,
	}
	downReq = downReq.WithContext(streamCtx)

	upURL := c.baseURL
	upURL.Path = c.baseURL.Path + sessionID
	upReq := &http.Request{
		Method: http.MethodPost,
		Body:   uploadPipe,
		URL:    &upURL,
		Header: c.buildHeaders(&upURL, true),
		Host:   c.host,
	}
	upReq = upReq.WithContext(streamCtx)

	conn := newXHTTPConn(uploadPipe, streamCancel)

	go func() {
		resp, err := c.doRoundTrip(dialCtx, upReq)
		if err != nil {
			uploadPipe.CloseWithError(err)
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()

	go func() {
		response, err := c.doRoundTrip(dialCtx, downReq)
		if err != nil {
			uploadPipe.CloseWithError(err)
			conn.setup(nil, err)
			return
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			statusErr := E.New("v2ray-xhttp: unexpected status: ", response.Status)
			uploadPipe.CloseWithError(statusErr)
			conn.setup(nil, statusErr)
			return
		}
		conn.setup(response.Body, nil)
	}()

	return conn, nil
}

func (c *Client) dialPacketUp(dialCtx context.Context) (net.Conn, error) {
	sessionID := uuid.Must(uuid.NewV4()).String()
	streamCtx, streamCancel := context.WithCancel(c.ctx)

	downURL := c.baseURL
	downURL.Path = c.baseURL.Path + sessionID
	downReq := &http.Request{
		Method: http.MethodGet,
		URL:    &downURL,
		Header: c.buildHeaders(&downURL, false),
		Host:   c.host,
	}
	downReq = downReq.WithContext(streamCtx)

	writer := &packetUpWriter{
		ctx:       streamCtx,
		dialCtx:   dialCtx,
		client:    c,
		sessionID: sessionID,
	}
	conn := newXHTTPConn(writer, streamCancel)

	go func() {
		response, err := c.doRoundTrip(dialCtx, downReq)
		if err != nil {
			_ = writer.Close()
			conn.setup(nil, err)
			return
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			statusErr := E.New("v2ray-xhttp: unexpected status: ", response.Status)
			_ = writer.Close()
			conn.setup(nil, statusErr)
			return
		}
		conn.setup(response.Body, nil)
	}()

	return conn, nil
}

type packetUpWriter struct {
	ctx       context.Context
	dialCtx   context.Context
	client    *Client
	sessionID string
	seq       atomic.Int64
	mu        sync.Mutex
	closed    bool
}

func (w *packetUpWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, net.ErrClosed
	}

	written := 0
	maxChunk := w.client.scMaxEachPostBytes
	for len(p) > 0 {
		chunk := p
		if len(chunk) > maxChunk {
			chunk = p[:maxChunk]
		}
		seq := w.seq.Add(1) - 1

		reqURL := w.client.baseURL
		reqURL.Path = w.client.baseURL.Path + w.sessionID + "/" + strconv.FormatInt(seq, 10)
		req := &http.Request{
			Method:        http.MethodPost,
			URL:           &reqURL,
			Header:        w.client.buildHeaders(&reqURL, false),
			Host:          w.client.host,
			Body:          io.NopCloser(bytes.NewReader(chunk)),
			ContentLength: int64(len(chunk)),
		}
		req = req.WithContext(w.ctx)

		resp, err := w.client.doRoundTrip(w.dialCtx, req)
		if err != nil {
			return written, err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return written, E.New("v2ray-xhttp: packet-up status: ", resp.Status)
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

func (w *packetUpWriter) Close() error {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	return nil
}

func (c *Client) Close() error {
	if c.h2Pool != nil {
		c.h2Pool.closeAll()
	}
	if c.h1Transport != nil {
		c.h1Transport.CloseIdleConnections()
	}
	return nil
}

// bufferedPipe decouples VLESS writes from HTTP/2 frame writes with a bounded
// in-memory buffer, avoiding lockstep goroutine rendezvous overhead of io.Pipe.
type bufferedPipe struct {
	mu      sync.Mutex
	cond    *sync.Cond
	buf     bytes.Buffer
	maxSize int
	closed  bool
	err     error
}

func newBufferedPipe(maxSize int) *bufferedPipe {
	p := &bufferedPipe{maxSize: maxSize}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *bufferedPipe) Read(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.buf.Len() == 0 {
		if p.closed {
			if p.err != nil {
				return 0, p.err
			}
			return 0, io.EOF
		}
		p.cond.Wait()
	}
	n, err := p.buf.Read(b)
	p.cond.Broadcast()
	return n, err
}

func (p *bufferedPipe) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := 0
	for len(b) > 0 {
		for p.buf.Len() >= p.maxSize && !p.closed {
			p.cond.Wait()
		}
		if p.closed {
			if p.err != nil {
				return total, p.err
			}
			return total, io.ErrClosedPipe
		}
		avail := p.maxSize - p.buf.Len()
		if avail > len(b) {
			avail = len(b)
		}
		n, _ := p.buf.Write(b[:avail])
		total += n
		b = b[n:]
		p.cond.Signal()
	}
	return total, nil
}

func (p *bufferedPipe) Close() error {
	p.CloseWithError(nil)
	return nil
}

func (p *bufferedPipe) CloseWithError(err error) {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		p.err = err
		p.cond.Broadcast()
	}
	p.mu.Unlock()
}

// xhttpConn safely manages lifecycle between async RoundTrip response setup
// and Close(), preventing body leaks and context cancellation races.
type xhttpConn struct {
	mu     sync.Mutex
	reader io.ReadCloser
	writer io.WriteCloser
	cancel context.CancelFunc
	ready  chan struct{}
	err    error
	closed bool
}

func newXHTTPConn(writer io.WriteCloser, cancel context.CancelFunc) *xhttpConn {
	return &xhttpConn{
		writer: writer,
		cancel: cancel,
		ready:  make(chan struct{}),
	}
}

func (c *xhttpConn) setup(reader io.ReadCloser, err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		if reader != nil {
			_ = reader.Close()
		}
		return
	}
	c.reader = reader
	c.err = err
	close(c.ready)
	c.mu.Unlock()
}

func (c *xhttpConn) Read(b []byte) (int, error) {
	<-c.ready
	c.mu.Lock()
	r := c.reader
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return 0, err
	}
	if r == nil {
		return 0, net.ErrClosed
	}
	n, rErr := r.Read(b)
	return n, baderror.WrapH2(rErr)
}

func (c *xhttpConn) Write(b []byte) (int, error) {
	n, err := c.writer.Write(b)
	return n, baderror.WrapH2(err)
}

func (c *xhttpConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	r := c.reader
	w := c.writer
	cancel := c.cancel
	select {
	case <-c.ready:
	default:
		c.err = net.ErrClosed
		close(c.ready)
	}
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return common.Close(r, w)
}

func (c *xhttpConn) LocalAddr() net.Addr                { return M.Socksaddr{} }
func (c *xhttpConn) RemoteAddr() net.Addr               { return M.Socksaddr{} }
func (c *xhttpConn) SetDeadline(t time.Time) error      { return os.ErrInvalid }
func (c *xhttpConn) SetReadDeadline(t time.Time) error  { return os.ErrInvalid }
func (c *xhttpConn) SetWriteDeadline(t time.Time) error { return os.ErrInvalid }
func (c *xhttpConn) NeedAdditionalReadDeadline() bool   { return true }
