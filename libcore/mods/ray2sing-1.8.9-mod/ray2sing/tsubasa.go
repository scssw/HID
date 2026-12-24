package ray2sing

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	C "github.com/sagernet/sing-box/constant"
	T "github.com/sagernet/sing-box/option"
)

// TsubasaSingbox parses a tsubasa:// share-link into a sing-box Outbound.
//
// Supports both yamabiko/tsubasa native URIs and 3x-ui / panel-generated URIs:
//
//	tsubasa://PASSWORD@host:port?obfs=tls&transport=udp&sni=example.com&look=quic&via=RELAYPW#Name
//	tsubasa://PASSWORD@host:port?ip=10.9.0.2&fec=1&obfs=1&streams=1&transport=auto#Name
func TsubasaSingbox(tsubasaURL string) (*T.Outbound, error) {
	u, err := url.Parse(strings.TrimSpace(tsubasaURL))
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(u.Scheme, "tsubasa") {
		return nil, fmt.Errorf("tsubasa: unexpected scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("tsubasa: missing host")
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil || host == "" {
		return nil, fmt.Errorf("tsubasa: server must be host:port")
	}
	// Support port range syntax like "15300-15307" by taking the first port
	// (tsubasa's handshake learns the full server port range automatically).
	if firstPort, _, hasRange := strings.Cut(portStr, "-"); hasRange {
		portStr = firstPort
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum <= 0 || portNum > 0xFFFF {
		return nil, fmt.Errorf("tsubasa: invalid port %q", portStr)
	}

	var password string
	if u.User != nil {
		password = u.User.Username()
		if suffix, ok := u.User.Password(); ok {
			password += ":" + suffix
		}
	}
	if password == "" {
		return nil, fmt.Errorf("tsubasa: missing password")
	}

	q := u.Query()
	decoded := make(map[string]string, len(q))
	for k, vals := range q {
		normKey := strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(k), "_", ""), "-", "")
		decoded[normKey] = strings.Join(vals, ",")
	}

	transport := strings.ToLower(strings.TrimSpace(decoded["transport"]))
	switch transport {
	case "", "udp":
		transport = "udp"
	case "tcp":
	case "faketcp", "fake-tcp":
		transport = "faketcp"
	case "auto", "faketcp-auto", "fake-tcp-auto", "faketcpauto":
		transport = "auto"
	default:
		return nil, fmt.Errorf("tsubasa: unsupported transport %q", decoded["transport"])
	}

	via := q.Get("via")
	if via != "" && transport == "tcp" {
		return nil, fmt.Errorf("tsubasa: via is not supported over transport=tcp")
	}

	rawObfs := strings.ToLower(strings.TrimSpace(decoded["obfs"]))
	rawPrefix := strings.ToLower(strings.TrimSpace(decoded["obfsprefix"]))
	var obfsEnabled bool
	var obfsPrefix string
	obfsExplicitOff := false
	switch rawObfs {
	case "", "0", "false", "no", "off", "none":
		if rawObfs != "" {
			obfsExplicitOff = true
		}
	case "1", "true", "yes", "on", "plain":
		obfsEnabled = true
		obfsPrefix = "none"
	case "tls":
		obfsEnabled = true
		obfsPrefix = "tls"
	default:
		return nil, fmt.Errorf("tsubasa: invalid obfs %q", rawObfs)
	}
	switch rawPrefix {
	case "":
	case "tls":
		obfsPrefix = "tls"
		if !obfsExplicitOff {
			obfsEnabled = true
		}
	case "none", "plain":
		obfsPrefix = "none"
	default:
		return nil, fmt.Errorf("tsubasa: invalid obfs_prefix %q", rawPrefix)
	}

	sni := firstNonEmptyStr(q.Get("sni"), decoded["lookname"])
	look := strings.ToLower(strings.TrimSpace(decoded["look"]))
	if look == "none" || look == "0" || look == "false" || look == "off" {
		look = ""
	}
	switch look {
	case "":
	case "quic":
		if sni == "" {
			return nil, fmt.Errorf("tsubasa: look=quic requires sni")
		}
		if transport != "udp" && transport != "auto" {
			return nil, fmt.Errorf("tsubasa: look=quic is incompatible with transport=%s", transport)
		}
		// Look replaces outer obfuscation; clear obfs cleanly if panel emitted both.
		obfsEnabled = false
		obfsPrefix = ""
	case "tls":
		if sni == "" {
			return nil, fmt.Errorf("tsubasa: look=tls requires sni")
		}
		if transport != "tcp" && transport != "faketcp" && transport != "auto" {
			return nil, fmt.Errorf("tsubasa: look=tls is incompatible with transport=%s", transport)
		}
		obfsEnabled = false
		obfsPrefix = ""
	default:
		return nil, fmt.Errorf("tsubasa: invalid look %q", look)
	}

	opts := T.TsubasaOutboundOptions{
		DialerOptions: getDialerOptions(decoded),
		ServerOptions: T.ServerOptions{
			Server:     host,
			ServerPort: uint16(portNum),
		},
		Password:   password,
		Transport:  transport,
		Obfs:       obfsEnabled,
		ObfsPrefix: obfsPrefix,
		SNI:        sni,
		Look:       look,
		Via:        via,
	}

	if v := firstNonEmptyStr(decoded["insecure"], decoded["allowinsecure"]); v != "" {
		opts.Insecure = parseTsubasaBool(v)
	}
	if v := decoded["fec"]; v != "" {
		opts.FEC = parseTsubasaBool(v)
	}
	if v := decoded["cc"]; v != "" {
		opts.CC = parseTsubasaBool(v)
	}
	if v := decoded["streams"]; v != "" && !parseTsubasaBool(v) {
		opts.DisableStreams = true
	}
	if v := decoded["mtu"]; v != "" {
		if n, perr := strconv.Atoi(v); perr == nil && n > 0 {
			opts.MTU = n
		}
	}
	if v := decoded["paths"]; v != "" {
		if n, perr := strconv.Atoi(v); perr == nil && n > 0 {
			opts.Paths = n
		}
	}
	if v := decoded["keepalive"]; v != "" {
		if dur, perr := T.ParseDuration(v); perr == nil {
			opts.Keepalive = dur
		}
	}
	if v := firstNonEmptyStr(decoded["tunaddress"], decoded["tunaddr"], decoded["ip"]); v != "" {
		opts.TunAddress = v
	}
	if v := decoded["maxrate"]; v != "" {
		opts.MaxRate = v
	}
	if v := decoded["reorderdepth"]; v != "" {
		if n, perr := strconv.Atoi(v); perr == nil && n > 0 {
			opts.ReorderDepth = n
		}
	}
	if v := decoded["reorderhold"]; v != "" {
		if dur, perr := T.ParseDuration(v); perr == nil {
			opts.ReorderHold = dur
		}
	}
	if v := decoded["connwindow"]; v != "" {
		if sz, ok := parseTsubasaBytes(v); ok {
			opts.ConnWindow = sz
		}
	}
	if v := decoded["streamwindow"]; v != "" {
		if sz, ok := parseTsubasaBytes(v); ok {
			opts.StreamWindow = sz
		}
	}
	if v := decoded["hop"]; v != "" {
		if dur, perr := T.ParseDuration(v); perr == nil {
			opts.Hop = dur
		}
	}

	tag := u.Fragment
	if tag == "" {
		tag = net.JoinHostPort(host, strconv.Itoa(portNum))
	}

	return &T.Outbound{
		Tag:            tag,
		Type:           C.TypeTsubasa,
		TsubasaOptions: opts,
	}, nil
}

func parseTsubasaBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func parseTsubasaBytes(v string) (uint64, bool) {
	s := strings.ToUpper(strings.TrimSpace(v))
	if s == "" {
		return 0, false
	}
	s = strings.TrimSuffix(s, "B")
	mult := uint64(1)
	switch {
	case strings.HasSuffix(s, "K"):
		mult = 1 << 10
		s = strings.TrimSuffix(s, "K")
	case strings.HasSuffix(s, "M"):
		mult = 1 << 20
		s = strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "G"):
		mult = 1 << 30
		s = strings.TrimSuffix(s, "G")
	}
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	if err != nil || n == 0 {
		return 0, false
	}
	return n * mult, true
}
