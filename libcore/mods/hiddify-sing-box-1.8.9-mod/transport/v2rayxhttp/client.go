package v2rayxhttp

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofrs/uuid/v5"
	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/tls"
	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing-box/transport/v2rayhttp"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"golang.org/x/net/http2"
)

var _ adapter.V2RayClientTransport = (*Client)(nil)

const (
	defaultUserAgent         = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	defaultMaxEachPostBytes  = 1000000
	defaultPaddingMinBytes   = 100
	defaultPaddingMaxBytes   = 1000
)

type Client struct {
	ctx                context.Context
	dialer             N.Dialer
	serverAddr         M.Socksaddr
	transport          http.RoundTripper
	http2              bool
	baseURL            url.URL
	host               string
	mode               string
	headers            http.Header
	paddingMin         int
	paddingMax         int
	scMaxEachPostBytes int
}

func NewClient(
	ctx context.Context,
	dialer N.Dialer,
	serverAddr M.Socksaddr,
	options option.V2RayXHTTPOptions,
	tlsConfig tls.Config,
) (adapter.V2RayClientTransport, error) {
	var transport http.RoundTripper
	useHTTP2 := tlsConfig != nil

	if !useHTTP2 {
		transport = &http.Transport{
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
		transport = &http2.Transport{
			ReadIdleTimeout: idleTimeout,
			PingTimeout:     pingTimeout,
			DialTLSContext: func(ctx context.Context, network, addr string, cfg *tls.STDConfig) (net.Conn, error) {
				return tls.DialHandshake(ctx, dialer, M.ParseSocksaddr(addr), tlsConfig)
			},
		}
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
		transport:          transport,
		http2:              useHTTP2,
		baseURL:            baseURL,
		host:               host,
		mode:               mode,
		headers:            headers,
		paddingMin:         padMin,
		paddingMax:         padMax,
		scMaxEachPostBytes: maxPost,
	}, nil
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

func (c *Client) buildHeaders(reqURL *url.URL) http.Header {
	hdr := c.headers.Clone()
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

func (c *Client) dialStreamOne(ctx context.Context) (net.Conn, error) {
	pipeInReader, pipeInWriter := io.Pipe()
	reqURL := c.baseURL
	request := &http.Request{
		Method: http.MethodPost,
		Body:   pipeInReader,
		URL:    &reqURL,
		Header: c.buildHeaders(&reqURL),
		Host:   c.host,
	}
	request = request.WithContext(ctx)

	conn := v2rayhttp.NewLateHTTPConn(pipeInWriter)
	go func() {
		response, err := c.transport.RoundTrip(request)
		if err != nil {
			_ = pipeInReader.CloseWithError(err)
			conn.Setup(nil, err)
			return
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			statusErr := E.New("v2ray-xhttp: unexpected status: ", response.Status)
			_ = pipeInReader.CloseWithError(statusErr)
			conn.Setup(nil, statusErr)
			return
		}
		conn.Setup(response.Body, nil)
	}()
	return conn, nil
}

func (c *Client) dialStreamUp(ctx context.Context) (net.Conn, error) {
	sessionID := uuid.Must(uuid.NewV4()).String()
	pipeInReader, pipeInWriter := io.Pipe()

	downURL := c.baseURL
	downURL.Path = c.baseURL.Path + sessionID
	downReq := &http.Request{
		Method: http.MethodGet,
		URL:    &downURL,
		Header: c.buildHeaders(&downURL),
		Host:   c.host,
	}
	downReq = downReq.WithContext(ctx)

	upURL := c.baseURL
	upURL.Path = c.baseURL.Path + sessionID
	upReq := &http.Request{
		Method: http.MethodPost,
		Body:   pipeInReader,
		URL:    &upURL,
		Header: c.buildHeaders(&upURL),
		Host:   c.host,
	}
	upReq = upReq.WithContext(ctx)

	conn := v2rayhttp.NewLateHTTPConn(pipeInWriter)

	go func() {
		resp, err := c.transport.RoundTrip(upReq)
		if err != nil {
			_ = pipeInReader.CloseWithError(err)
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()

	go func() {
		response, err := c.transport.RoundTrip(downReq)
		if err != nil {
			_ = pipeInWriter.CloseWithError(err)
			conn.Setup(nil, err)
			return
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			statusErr := E.New("v2ray-xhttp: unexpected status: ", response.Status)
			_ = pipeInWriter.CloseWithError(statusErr)
			conn.Setup(nil, statusErr)
			return
		}
		conn.Setup(response.Body, nil)
	}()

	return conn, nil
}

func (c *Client) dialPacketUp(ctx context.Context) (net.Conn, error) {
	sessionID := uuid.Must(uuid.NewV4()).String()

	downURL := c.baseURL
	downURL.Path = c.baseURL.Path + sessionID
	downReq := &http.Request{
		Method: http.MethodGet,
		URL:    &downURL,
		Header: c.buildHeaders(&downURL),
		Host:   c.host,
	}
	downReq = downReq.WithContext(ctx)

	writer := &packetUpWriter{
		ctx:       ctx,
		client:    c,
		sessionID: sessionID,
	}
	conn := v2rayhttp.NewLateHTTPConn(writer)

	go func() {
		response, err := c.transport.RoundTrip(downReq)
		if err != nil {
			_ = writer.Close()
			conn.Setup(nil, err)
			return
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			statusErr := E.New("v2ray-xhttp: unexpected status: ", response.Status)
			_ = writer.Close()
			conn.Setup(nil, statusErr)
			return
		}
		conn.Setup(response.Body, nil)
	}()

	return conn, nil
}

type packetUpWriter struct {
	ctx       context.Context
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
			Header:        w.client.buildHeaders(&reqURL),
			Host:          w.client.host,
			Body:          io.NopCloser(bytes.NewReader(chunk)),
			ContentLength: int64(len(chunk)),
		}
		req = req.WithContext(w.ctx)

		resp, err := w.client.transport.RoundTrip(req)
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
	c.transport = v2rayhttp.ResetTransport(c.transport)
	return nil
}
