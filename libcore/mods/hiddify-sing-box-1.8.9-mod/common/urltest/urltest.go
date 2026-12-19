package urltest

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/imkira/go-observer/v2"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type History struct {
	Time  time.Time `json:"time"`
	Delay uint16    `json:"delay"`
}

type HistoryStorage struct {
	access       sync.RWMutex
	delayHistory map[string]*History
	updateHook   observer.Property[int]
}

func NewHistoryStorage() *HistoryStorage {
	return &HistoryStorage{
		delayHistory: make(map[string]*History),
	}
}

func (s *HistoryStorage) SetHook(hook observer.Property[int]) {
	s.updateHook = hook
}

func (s *HistoryStorage) LoadURLTestHistory(tag string) *History {
	if s == nil {
		return nil
	}
	s.access.RLock()
	defer s.access.RUnlock()
	return s.delayHistory[tag]
}

func (s *HistoryStorage) DeleteURLTestHistory(tag string) {
	s.access.Lock()
	delete(s.delayHistory, tag)
	s.access.Unlock()
	s.notifyUpdated()
}

func (s *HistoryStorage) StoreURLTestHistory(tag string, history *History) {
	s.access.Lock()
	s.delayHistory[tag] = history
	s.access.Unlock()
	s.notifyUpdated()
}

func (s *HistoryStorage) notifyUpdated() {
	updateHook := s.updateHook
	if updateHook != nil {
		updateHook.Update(1)
		// select {
		// case updateHook <- struct{}{}:
		// default:
		// }
	}
}

func (s *HistoryStorage) Close() error {
	s.updateHook = nil
	return nil
}

const (
	// DefaultURLTestTimeout is the per-outbound timeout used for URLTest probes,
	// giving cold TLS/AnyTLS/SSR handshakes + unified-delay probes enough headroom.
	DefaultURLTestTimeout = 8 * time.Second
	secondPassMaxTimeout  = 3 * time.Second
)

func elapsedDelayMs(start time.Time) uint16 {
	ms := time.Since(start) / time.Millisecond
	if ms < 1 {
		return 1
	}
	if ms > 65534 {
		return 65534
	}
	return uint16(ms)
}

// URLTest measures proxy latency using Clash/Mihomo-style unified delay:
//   1. Establishes the proxy tunnel via detour.DialContext first so DNS lookup
//      and proxy TCP/TLS/AnyTLS/SSR handshakes are excluded uniformly across
//      all protocols (not only N.EarlyConn protocols).
//   2. Sends a first HTTP GET request to complete any lazy EarlyConn handshake,
//      remote target connect, and target TLS handshake.
//   3. Sends a second HTTP GET request over the same keep-alive connection to
//      measure pure end-to-end 1-RTT latency. If the second request cannot
//      reuse the connection (e.g. Connection: close) or times out, it falls
//      back to the first post-dial RTT so working nodes are never missed.
func URLTest(ctx context.Context, link string, detour N.Dialer) (t uint16, err error) {
	if link == "" {
		link = "https://www.gstatic.com/generate_204"
	}
	linkURL, err := url.Parse(link)
	if err != nil {
		return
	}
	hostname := linkURL.Hostname()
	port := linkURL.Port()
	if port == "" {
		switch linkURL.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}

	instance, err := detour.DialContext(ctx, "tcp", M.ParseSocksaddrHostPortStr(hostname, port))
	if err != nil {
		return
	}
	defer instance.Close()

	var connUsed atomic.Bool
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if connUsed.Swap(true) {
				return nil, E.New("urltest: keep-alive connection not reused")
			}
			return instance, nil
		},
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true,
		},
		DisableCompression: true,
		MaxIdleConns:       1,
	}
	client := http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()

	// Pass 1: warm up lazy protocol handshakes (EarlyConn) and target TLS.
	firstStart := time.Now()
	req1, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return
	}
	req1.Header.Set("Connection", "keep-alive")
	resp1, err := client.Do(req1)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp1.Body)
	resp1.Body.Close()
	firstDelay := elapsedDelayMs(firstStart)

	// Pass 2: measure pure 1-RTT over the established keep-alive connection.
	pass2Ctx, pass2Cancel := context.WithTimeout(ctx, secondPassMaxTimeout)
	defer pass2Cancel()
	secondStart := time.Now()
	req2, err := http.NewRequestWithContext(pass2Ctx, http.MethodGet, link, nil)
	if err != nil {
		return firstDelay, nil
	}
	req2.Header.Set("Connection", "close")
	resp2, err := client.Do(req2)
	if err != nil {
		// Pass 1 already proved the node works; fall back instead of failing.
		return firstDelay, nil
	}
	_, _ = io.Copy(io.Discard, resp2.Body)
	resp2.Body.Close()
	secondDelay := elapsedDelayMs(secondStart)
	if firstDelay < secondDelay {
		return firstDelay, nil
	}
	return secondDelay, nil
}
