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
// Format (compatible with yamabiko/internal/subscribe):
//
//	tsubasa://PASSWORD@host:port?obfs=tls&transport=udp&sni=example.com&look=quic&via=RELAYPW#Name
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
		decoded[strings.ReplaceAll(strings.ToLower(k), "_", "")] = strings.Join(vals, ",")
	}

	transport := strings.ToLower(strings.TrimSpace(q.Get("transport")))
	if transport == "" {
		transport = "udp"
	}
	switch transport {
	case "udp", "tcp", "faketcp", "faketcp-auto":
	default:
		return nil, fmt.Errorf("tsubasa: unsupported transport %q", transport)
	}

	via := q.Get("via")
	if via != "" && transport == "tcp" {
		return nil, fmt.Errorf("tsubasa: via is not supported over transport=tcp")
	}

	obfsPrefix := strings.ToLower(strings.TrimSpace(q.Get("obfs")))
	switch obfsPrefix {
	case "", "none", "tls":
	default:
		return nil, fmt.Errorf("tsubasa: invalid obfs %q", obfsPrefix)
	}
	obfsEnabled := obfsPrefix != "" && obfsPrefix != "none"

	sni := q.Get("sni")
	look := strings.ToLower(strings.TrimSpace(q.Get("look")))
	switch look {
	case "":
	case "quic":
		if sni == "" {
			return nil, fmt.Errorf("tsubasa: look=quic requires sni")
		}
		if transport != "udp" && transport != "faketcp-auto" {
			return nil, fmt.Errorf("tsubasa: look=quic is incompatible with transport=%s", transport)
		}
		if obfsEnabled {
			return nil, fmt.Errorf("tsubasa: look=quic conflicts with obfs")
		}
	case "tls":
		if sni == "" {
			return nil, fmt.Errorf("tsubasa: look=tls requires sni")
		}
		if transport != "tcp" && transport != "faketcp" {
			return nil, fmt.Errorf("tsubasa: look=tls is incompatible with transport=%s", transport)
		}
		if obfsEnabled {
			return nil, fmt.Errorf("tsubasa: look=tls conflicts with obfs")
		}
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
		opts.Insecure = v == "1" || strings.EqualFold(v, "true")
	}
	if v := decoded["fec"]; v != "" {
		opts.FEC = v == "1" || strings.EqualFold(v, "true")
	}
	if v := decoded["cc"]; v != "" {
		opts.CC = v == "1" || strings.EqualFold(v, "true")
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
	if v := firstNonEmptyStr(decoded["tunaddress"], decoded["tunaddr"]); v != "" {
		opts.TunAddress = v
	}

	tag := u.Fragment
	if tag == "" {
		tag = u.Host
	}

	return &T.Outbound{
		Tag:            tag,
		Type:           C.TypeTsubasa,
		TsubasaOptions: opts,
	}, nil
}
