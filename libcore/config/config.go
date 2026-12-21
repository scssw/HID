package config

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/option"
	dns "github.com/sagernet/sing-dns"
)

const (
	DNSRemoteTag       = "dns-remote"
	DNSLocalTag        = "dns-local"
	DNSDirectTag       = "dns-direct"
	DNSECHTag          = "dns-ech"
	DNSBlockTag        = "dns-block"
	DNSFakeTag         = "dns-fake"
	DNSTricksDirectTag = "dns-trick-direct"

	OutboundDirectTag         = "direct"
	OutboundBypassTag         = "bypass"
	OutboundBlockTag          = "block"
	OutboundSelectTag         = "select"
	OutboundURLTestTag        = "auto"
	OutboundDNSTag            = "dns-out"
	OutboundDirectFragmentTag = "direct-fragment"

	InboundTUNTag   = "tun-in"
	InboundMixedTag = "mixed-in"
	InboundDNSTag   = "dns-in"
)

var OutboundMainProxyTag = OutboundSelectTag

// configTempPath is the app-sandbox temp directory set by v2.Setup().
// On Android, os.TempDir() returns /data/local/tmp/ which is NOT writable
// by the app. This variable holds the real writable temp path.
var configTempPath string

// SetTempPath sets the writable temp directory for the config package.
func SetTempPath(p string) { configTempPath = p }

// tempDir returns the best available temp directory.
func tempDir() string {
	if configTempPath != "" {
		return configTempPath
	}
	return os.TempDir()
}

//go:embed geoip-cn.srs geosite-cn.srs
var embeddedRuleSets embed.FS

func BuildConfigJson(configOpt HiddifyOptions, input option.Options) (string, error) {
	options, err := BuildConfig(configOpt, input)
	if err != nil {
		return "", err
	}
	var buffer bytes.Buffer
	json.NewEncoder(&buffer)
	encoder := json.NewEncoder(&buffer)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(options)
	if err != nil {
		return "", err
	}
	return buffer.String(), nil
}

// TODO include selectors
func BuildConfig(opt HiddifyOptions, input option.Options) (*option.Options, error) {
	fmt.Printf("config options: %++v\n", opt)

	var options option.Options
	if opt.EnableFullConfig {
		options.Inbounds = input.Inbounds
		options.DNS = input.DNS
		options.Route = input.Route
	}

	setClashAPI(&options, &opt)
	setLog(&options, &opt)
	if err := setInbound(&options, &opt); err != nil {
		return nil, err
	}
	setDns(&options, &opt)
	setRoutingOptions(&options, &opt)
	setFakeDns(&options, &opt)
	err := setOutbounds(&options, &input, &opt)
	if err != nil {
		return nil, err
	}

	return &options, nil
}

func addForceDirect(options *option.Options, opt *HiddifyOptions, directDNSDomains map[string]bool, echDNSDomains map[string]bool) {
	remoteDNSAddress := opt.RemoteDnsAddress
	if strings.Contains(remoteDNSAddress, "://") {
		remoteDNSAddress = strings.SplitAfter(remoteDNSAddress, "://")[1]
	}
	parsedUrl, err := url.Parse(fmt.Sprintf("https://%s", remoteDNSAddress))
	if err == nil && net.ParseIP(parsedUrl.Host) == nil {
		directDNSDomains[parsedUrl.Host] = true
	}
	if len(directDNSDomains) > 0 {
		directDNSDomainskeys := make([]string, 0, len(directDNSDomains))
		for key := range directDNSDomains {
			directDNSDomainskeys = append(directDNSDomainskeys, key)
		}

		domains := strings.Join(directDNSDomainskeys, ",")
		directRule := Rule{Domains: domains, Outbound: OutboundBypassTag}
		dnsRule := directRule.MakeDNSRule()
		dnsRule.Server = DNSDirectTag
		options.DNS.Rules = append([]option.DNSRule{{Type: C.RuleTypeDefault, DefaultOptions: dnsRule}}, options.DNS.Rules...)
	}
	if len(echDNSDomains) > 0 {
		// Resolve Type 65 (HTTPS) ECH config records for proxy outbounds via direct
		// DoH to avoid (a) bootstrap deadlock through the proxy itself and (b) ISP/GFW
		// UDP-53 stripping of HTTPS/ECH records.
		echServerTag := DNSDirectTag
		directAddrLower := strings.ToLower(strings.TrimSpace(opt.DirectDnsAddress))
		if !strings.HasPrefix(directAddrLower, "https://") && !strings.HasPrefix(directAddrLower, "tls://") {
			echDoHAddr := "https://1.1.1.1/dns-query"
			if strings.EqualFold(opt.Region, "cn") {
				echDoHAddr = "https://223.5.5.5/dns-query"
			}
			options.DNS.Servers = append(options.DNS.Servers, option.DNSServerOptions{
				Tag:      DNSECHTag,
				Address:  echDoHAddr,
				Strategy: resolveDirectStrategy(opt),
				Detour:   OutboundDirectTag,
			})
			echServerTag = DNSECHTag
		}
		echKeys := make([]string, 0, len(echDNSDomains))
		for key := range echDNSDomains {
			echKeys = append(echKeys, key)
		}
		echRule := option.DefaultDNSRule{
			Domain:    echKeys,
			QueryType: []option.DNSQueryType{option.DNSQueryType(65)},
			Server:    echServerTag,
		}
		options.DNS.Rules = append([]option.DNSRule{{Type: C.RuleTypeDefault, DefaultOptions: echRule}}, options.DNS.Rules...)
	}
}

func extractECHQueryDomain(out option.Outbound) string {
	var tlsOpt *option.OutboundTLSOptions
	var server string
	switch out.Type {
	case C.TypeVLESS:
		tlsOpt = out.VLESSOptions.TLS
		server = out.VLESSOptions.Server
	case C.TypeVMess:
		tlsOpt = out.VMessOptions.TLS
		server = out.VMessOptions.Server
	case C.TypeTrojan:
		tlsOpt = out.TrojanOptions.TLS
		server = out.TrojanOptions.Server
	case C.TypeHysteria2:
		tlsOpt = out.Hysteria2Options.TLS
		server = out.Hysteria2Options.Server
	case C.TypeHysteria:
		tlsOpt = out.HysteriaOptions.TLS
		server = out.HysteriaOptions.Server
	case C.TypeTUIC:
		tlsOpt = out.TUICOptions.TLS
		server = out.TUICOptions.Server
	case C.TypeHTTP:
		tlsOpt = out.HTTPOptions.TLS
		server = out.HTTPOptions.Server
	case C.TypeAnyTLS:
		tlsOpt = out.AnyTLSOptions.TLS
		server = out.AnyTLSOptions.Server
	}
	if tlsOpt == nil || !tlsOpt.Enabled || tlsOpt.ECH == nil || !tlsOpt.ECH.Enabled {
		return ""
	}
	if len(tlsOpt.ECH.Config) > 0 || tlsOpt.ECH.ConfigPath != "" {
		return ""
	}
	target := strings.TrimSpace(tlsOpt.ServerName)
	if target == "" {
		target = strings.TrimSpace(server)
	}
	if target == "" || net.ParseIP(target) != nil {
		return ""
	}
	return strings.ToLower(target)
}

func setOutbounds(options *option.Options, input *option.Options, opt *HiddifyOptions) error {
	directDNSDomains := make(map[string]bool)
	echDNSDomains := make(map[string]bool)
	var outbounds []option.Outbound
	var tags []string
	OutboundMainProxyTag = OutboundSelectTag
	// inbound==warp over proxies
	// outbound==proxies over warp
	if opt.Warp.EnableWarp {
		for _, out := range input.Outbounds {
			if out.Type == C.TypeCustom {
				if warp, ok := out.CustomOptions["warp"].(map[string]interface{}); ok {
					key, _ := warp["key"].(string)
					if key == "p1" {
						opt.Warp.EnableWarp = false
						break
					}
				}
			}
			if out.Type == C.TypeWireGuard && (out.WireGuardOptions.PrivateKey == opt.Warp.WireguardConfig.PrivateKey || out.WireGuardOptions.PrivateKey == "p1") {
				opt.Warp.EnableWarp = false
				break
			}
		}
	}
	if opt.Warp.EnableWarp && (opt.Warp.Mode == "warp_over_proxy" || opt.Warp.Mode == "proxy_over_warp") {
		out, err := GenerateWarpSingbox(opt.Warp.WireguardConfig, opt.Warp.CleanIP, opt.Warp.CleanPort, opt.Warp.FakePackets, opt.Warp.FakePacketSize, opt.Warp.FakePacketDelay, opt.Warp.FakePacketMode)
		if err != nil {
			return fmt.Errorf("failed to generate warp config: %v", err)
		}
		out.Tag = "Hiddify Warp ✅"
		if opt.Warp.Mode == "warp_over_proxy" {
			out.WireGuardOptions.Detour = OutboundSelectTag
			OutboundMainProxyTag = out.Tag
		} else {
			out.WireGuardOptions.Detour = OutboundDirectTag
		}
		patchWarp(out, opt, true, nil)
		outbounds = append(outbounds, *out)
		// tags = append(tags, out.Tag)
	}
	for _, out := range input.Outbounds {
		outbound, serverDomain, err := patchOutbound(out, *opt, options.DNS.StaticIPs)
		if err != nil {
			return err
		}

		if serverDomain != "" {
			directDNSDomains[serverDomain] = true
		}
		if echDomain := extractECHQueryDomain(*outbound); echDomain != "" {
			echDNSDomains[echDomain] = true
		}
		out = *outbound

		switch out.Type {
		case C.TypeDirect, C.TypeBlock, C.TypeDNS:
			continue
		case C.TypeSelector, C.TypeURLTest:
			continue
		case C.TypeCustom:
			continue
		default:
			if !strings.Contains(out.Tag, "§hide§") {
				tags = append(tags, out.Tag)
			}
			out = patchHiddifyWarpFromConfig(out, *opt)
			outbounds = append(outbounds, out)
		}
	}

	urlTest := option.Outbound{
		Type: C.TypeURLTest,
		Tag:  OutboundURLTestTag,
		URLTestOptions: option.URLTestOutboundOptions{
			Outbounds: tags,
			URL:       opt.ConnectionTestUrl,
			Interval:  option.Duration(opt.URLTestInterval.Duration()),
			// IdleTimeout: option.Duration(opt.URLTestIdleTimeout.Duration()),
			Tolerance:                 50,
			IdleTimeout:               option.Duration(opt.URLTestInterval.Duration().Nanoseconds() * 3),
			InterruptExistConnections: false,
		},
	}
	defaultSelect := urlTest.Tag

	// Preserve an explicit selector default from the source config when it
	// points to a real proxy node (full configs may already carry a
	// user-chosen default).
	for _, out := range input.Outbounds {
		if out.Type != C.TypeSelector {
			continue
		}
		candidateDefault := out.SelectorOptions.Default
		if candidateDefault == "" || candidateDefault == urlTest.Tag {
			continue
		}
		for _, tag := range tags {
			if tag == candidateDefault {
				defaultSelect = candidateDefault
				break
			}
		}
		if defaultSelect != urlTest.Tag {
			break
		}
	}

	// A config with exactly one proxy node should default to that node
	// instead of the auto (url-test) group.
	if defaultSelect == urlTest.Tag && len(tags) == 1 {
		defaultSelect = tags[0]
	}

	for _, tag := range tags {
		if strings.Contains(tag, "§default§") {
			defaultSelect = "§default§"
		}
	}

	selector := option.Outbound{
		Type: C.TypeSelector,
		Tag:  OutboundSelectTag,
		SelectorOptions: option.SelectorOutboundOptions{
			Outbounds:                 append([]string{urlTest.Tag}, tags...),
			Default:                   defaultSelect,
			InterruptExistConnections: true,
		},
	}

	outbounds = append([]option.Outbound{selector, urlTest}, outbounds...)

	options.Outbounds = append(
		outbounds,
		[]option.Outbound{
			{
				Tag:  OutboundDNSTag,
				Type: C.TypeDNS,
			},
			{
				Tag:  OutboundDirectTag,
				DirectOptions: option.DirectOutboundOptions{
					DialerOptions: option.DialerOptions{
						DomainStrategy: resolveDirectStrategy(opt),
					},
				},
				Type: C.TypeDirect,
			},
			{
				Tag:  OutboundDirectFragmentTag,
				Type: C.TypeDirect,
				DirectOptions: option.DirectOutboundOptions{
					DialerOptions: option.DialerOptions{
						TCPFastOpen: false,
						TLSFragment: option.TLSFragmentOptions{
							Enabled: true,
							Size:    opt.TLSTricks.FragmentSize,
							Sleep:   opt.TLSTricks.FragmentSleep,
						},
					},
				},
			},
			{
				Tag:  OutboundBypassTag,
				Type: C.TypeDirect,
			},
			{
				Tag:  OutboundBlockTag,
				Type: C.TypeBlock,
			},
		}...,
	)

	addForceDirect(options, opt, directDNSDomains, echDNSDomains)
	return nil
}

func setClashAPI(options *option.Options, opt *HiddifyOptions) {
	if opt.EnableClashApi {
		if opt.ClashApiSecret == "" {
			opt.ClashApiSecret = generateRandomString(16)
		}
		options.Experimental = &option.ExperimentalOptions{
			ClashAPI: &option.ClashAPIOptions{
				ExternalController: fmt.Sprintf("%s:%d", "127.0.0.1", opt.ClashApiPort),
				Secret:             opt.ClashApiSecret,
			},

			CacheFile: &option.CacheFileOptions{
				Enabled: true,
				Path:    "clash.db",
			},
		}
	}
}

func setLog(options *option.Options, opt *HiddifyOptions) {
	options.Log = &option.LogOptions{
		Level:        opt.LogLevel,
		Output:       opt.LogFile,
		Disabled:     false,
		Timestamp:    true,
		DisableColor: true,
	}
}

func setInbound(options *option.Options, opt *HiddifyOptions) error {
	var inboundDomainStrategy option.DomainStrategy
	if !opt.ResolveDestination {
		inboundDomainStrategy = option.DomainStrategy(dns.DomainStrategyAsIS)
	} else {
		inboundDomainStrategy = opt.IPv6Mode
	}
	if opt.EnableTunService {
		if ok, err := ActivateTunnelService(*opt); !ok || err != nil {
			return fmt.Errorf("activate tunnel service failed (ok=%v): %w", ok, err)
		}
	} else if opt.EnableTun {
		tunInbound := option.Inbound{
			Type: C.TypeTun,
			Tag:  InboundTUNTag,

			TunOptions: option.TunInboundOptions{
				Stack:                  opt.TUNStack,
				MTU:                    opt.MTU,
				AutoRoute:              true,
				StrictRoute:            opt.StrictRoute,
				EndpointIndependentNat: true,
				// GSO:                    runtime.GOOS != "windows",
				InboundOptions: option.InboundOptions{
					SniffEnabled:             true,
					SniffOverrideDestination: true,
					DomainStrategy:           inboundDomainStrategy,
				},
			},
		}
		switch opt.IPv6Mode {
		case option.DomainStrategy(dns.DomainStrategyUseIPv4):
			tunInbound.TunOptions.Inet4Address = []netip.Prefix{
				netip.MustParsePrefix("172.19.0.1/28"),
			}
		case option.DomainStrategy(dns.DomainStrategyUseIPv6):
			tunInbound.TunOptions.Inet6Address = []netip.Prefix{
				netip.MustParsePrefix("fdfe:dcba:9876::1/126"),
			}
		default:
			tunInbound.TunOptions.Inet4Address = []netip.Prefix{
				netip.MustParsePrefix("172.19.0.1/28"),
			}
			tunInbound.TunOptions.Inet6Address = []netip.Prefix{
				netip.MustParsePrefix("fdfe:dcba:9876::1/126"),
			}
		}
		options.Inbounds = append(options.Inbounds, tunInbound)

	}

	var bind string
	if opt.AllowConnectionFromLAN {
		bind = "0.0.0.0"
	} else {
		bind = "127.0.0.1"
	}

	options.Inbounds = append(
		options.Inbounds,
		option.Inbound{
			Type: C.TypeMixed,
			Tag:  InboundMixedTag,
			MixedOptions: option.HTTPMixedInboundOptions{
				ListenOptions: option.ListenOptions{
					Listen:     option.NewListenAddress(netip.MustParseAddr(bind)),
					ListenPort: opt.MixedPort,
					InboundOptions: option.InboundOptions{
						SniffEnabled:             true,
						SniffOverrideDestination: true,
						DomainStrategy:           inboundDomainStrategy,
					},
				},
				SetSystemProxy: opt.SetSystemProxy,
			},
		},
	)

	options.Inbounds = append(
		options.Inbounds,
		option.Inbound{
			Type: C.TypeDirect,
			Tag:  InboundDNSTag,
			DirectOptions: option.DirectInboundOptions{
				ListenOptions: option.ListenOptions{
					Listen:     option.NewListenAddress(netip.MustParseAddr(bind)),
					ListenPort: opt.LocalDnsPort,
				},
				// OverrideAddress: "1.1.1.1",
				// OverridePort:    53,
			},
		},
	)
	return nil
}

func resolveDirectStrategy(opt *HiddifyOptions) option.DomainStrategy {
	if opt.DirectDnsDomainStrategy != option.DomainStrategy(dns.DomainStrategyAsIS) {
		return opt.DirectDnsDomainStrategy
	}
	if opt.IPv6Mode == option.DomainStrategy(dns.DomainStrategyUseIPv4) {
		return option.DomainStrategy(dns.DomainStrategyUseIPv4)
	}
	return option.DomainStrategy(dns.DomainStrategyPreferIPv4)
}

func setDns(options *option.Options, opt *HiddifyOptions) {
	directStrategy := resolveDirectStrategy(opt)
	directDNSAddress := opt.DirectDnsAddress
	remoteDNSAddress := opt.RemoteDnsAddress
	if remoteDNSAddress == "udp://1.1.1.1" {
		remoteDNSAddress = "https://1.1.1.1/dns-query"
	}
	options.DNS = &option.DNSOptions{
		StaticIPs: map[string][]string{},
		DNSClientOptions: option.DNSClientOptions{
			IndependentCache: opt.IndependentDNSCache,
		},
		Final: DNSRemoteTag,
		Servers: []option.DNSServerOptions{
			{
				Tag:             DNSRemoteTag,
				Address:         remoteDNSAddress,
				AddressResolver: DNSDirectTag,
				Strategy:        opt.RemoteDnsDomainStrategy,
			},
			{
				Tag:     DNSTricksDirectTag,
				Address: "https://sky.rethinkdns.com/",
				// AddressResolver: "dns-local",
				Strategy: opt.DirectDnsDomainStrategy,
				Detour:   OutboundDirectFragmentTag,
			},
			{
				Tag:             DNSDirectTag,
				Address:         directDNSAddress,
				AddressResolver: DNSLocalTag,
				Strategy:        directStrategy,
				Detour:          OutboundDirectTag,
			},
			{
				Tag:     DNSLocalTag,
				Address: "local",
				Detour:  OutboundDirectTag,
			},
			{
				Tag:     DNSBlockTag,
				Address: "rcode://success",
			},
		},
	}
	// Avoid synchronous network lookup during config generation/validation
	// sky_rethinkdns := getIPs([]string{"www.speedtest.net", "sky.rethinkdns.com"})
	// if len(sky_rethinkdns) > 0 {
	// 	options.DNS.StaticIPs["sky.rethinkdns.com"] = sky_rethinkdns
	// }
}

func setFakeDns(options *option.Options, opt *HiddifyOptions) {
	if opt.EnableFakeDNS {
		inet4Range := netip.MustParsePrefix("198.18.0.0/15")
		inet6Range := netip.MustParsePrefix("fc00::/18")
		options.DNS.FakeIP = &option.DNSFakeIPOptions{
			Enabled:    true,
			Inet4Range: &inet4Range,
			Inet6Range: &inet6Range,
		}
		options.DNS.Servers = append(
			options.DNS.Servers,
			option.DNSServerOptions{
				Tag:      DNSFakeTag,
				Address:  "fakeip",
				Strategy: option.DomainStrategy(dns.DomainStrategyUseIPv4),
			},
		)
		options.DNS.Rules = append(
			options.DNS.Rules,
			option.DNSRule{
				Type: C.RuleTypeDefault,
				DefaultOptions: option.DefaultDNSRule{
					Inbound:      []string{InboundTUNTag},
					Server:       DNSFakeTag,
					DisableCache: true,
				},
			},
		)

	}
}

func appendRegionRuleSets(rulesets []option.RuleSet, region string, isAndroid bool) []option.RuleSet {
	if shouldUseEmbeddedRegionRuleSets(region, isAndroid) {
		geoIPPath := writeEmbeddedRuleSet("geoip-cn.srs")
		geoSitePath := writeEmbeddedRuleSet("geosite-cn.srs")
		return append(rulesets,
			option.RuleSet{
				Type:   C.RuleSetTypeLocal,
				Tag:    "geoip-" + region,
				Format: C.RuleSetFormatBinary,
				LocalOptions: option.LocalRuleSet{
					Path: geoIPPath,
				},
			},
			option.RuleSet{
				Type:   C.RuleSetTypeLocal,
				Tag:    "geosite-" + region,
				Format: C.RuleSetFormatBinary,
				LocalOptions: option.LocalRuleSet{
					Path: geoSitePath,
				},
			},
		)
	}

	return append(rulesets,
		option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geoip-" + region,
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/country/geoip-" + region + ".srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		},
		option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geosite-" + region,
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/country/geosite-" + region + ".srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		},
	)
}

func shouldUseEmbeddedRegionRuleSets(region string, isAndroid bool) bool {
	if !strings.EqualFold(region, "cn") {
		return false
	}
	// Always use embedded CN rules on all platforms (Android, Windows, macOS, Linux)
	// to avoid stalling when remote raw.githubusercontent.com is blocked.
	return true
}

func writeEmbeddedRuleSet(name string) string {
	target := filepath.Join(tempDir(), name)
	data, err := embeddedRuleSets.ReadFile(name)
	if err == nil {
		if writeErr := os.WriteFile(target, data, 0o644); writeErr != nil {
			target = name
			_ = os.WriteFile(target, data, 0o644)
		}
	}
	return target
}

func setRoutingOptions(options *option.Options, opt *HiddifyOptions) {
	dnsRules := []option.DefaultDNSRule{}
	routeRules := []option.Rule{}
	rulesets := []option.RuleSet{}
	isAndroid := runtime.GOOS == "android"
	routeRegion := opt.Region

	if opt.EnableTun && runtime.GOOS == "android" {
		routeRules = append(
			routeRules,
			option.Rule{
				Type: C.RuleTypeDefault,

				DefaultOptions: option.DefaultRule{
					Inbound:     []string{InboundTUNTag},
					PackageName: []string{"app.hiddify.com"},
					Outbound:    OutboundBypassTag,
				},
			},
		)
		// routeRules = append(
		// 	routeRules,
		// 	option.Rule{
		// 		Type: C.RuleTypeDefault,
		// 		DefaultOptions: option.DefaultRule{
		// 			ProcessName: []string{"Hiddify", "Hiddify.exe", "HiddifyCli", "HiddifyCli.exe"},
		// 			Outbound:    OutboundBypassTag,
		// 		},
		// 	},
		// )
	}
	routeRules = append(routeRules, option.Rule{
		Type: C.RuleTypeDefault,
		DefaultOptions: option.DefaultRule{
			Inbound:  []string{InboundDNSTag},
			Outbound: OutboundDNSTag,
		},
	})
	routeRules = append(routeRules, option.Rule{
		Type: C.RuleTypeDefault,
		DefaultOptions: option.DefaultRule{
			Port:     []uint16{53},
			Outbound: OutboundDNSTag,
		},
	})
	// Block QUIC (UDP 443) before regional direct rules so browsers consistently
	// use HTTP/2 over TCP (handled by the native kernel TCP stack in TUN mixed mode)
	// instead of user-space gVisor UDP for high-bandwidth domestic streams (e.g. Douyin).
	routeRules = append(routeRules, option.Rule{
		Type: C.RuleTypeDefault,
		DefaultOptions: option.DefaultRule{
			Network:  []string{"udp"},
			Port:     []uint16{443},
			Outbound: OutboundBlockTag,
		},
	})

	// {
	// 	Type: C.RuleTypeDefault,
	// 	DefaultOptions: option.DefaultRule{
	// 		ClashMode: "Direct",
	// 		Outbound:  OutboundDirectTag,
	// 	},
	// },
	// {
	// 	Type: C.RuleTypeDefault,
	// 	DefaultOptions: option.DefaultRule{
	// 		ClashMode: "Global",
	// 		Outbound:  OutboundMainProxyTag,
	// 	},
	// },	}

	// Block client/browser DNS queries for type 65 (HTTPS / SVCB) records to prevent
	// browsers from attempting QUIC / HTTP3 over UDP 443. Scoped to client inbounds
	// so sing-box's internal ECH config lookup (empty inbound) is never blocked.
	dnsRules = append(dnsRules, option.DefaultDNSRule{
		Inbound:   []string{InboundTUNTag, InboundMixedTag, InboundDNSTag},
		QueryType: []option.DNSQueryType{option.DNSQueryType(65)},
		Server:    DNSBlockTag,
	})

	if opt.BypassLAN {
		routeRules = append(
			routeRules,
			option.Rule{
				Type: C.RuleTypeDefault,
				DefaultOptions: option.DefaultRule{
					// GeoIP:    []string{"private"},
					IPIsPrivate: true,
					Outbound:    OutboundBypassTag,
				},
			},
		)
	}

	for _, rule := range opt.Rules {
		routeRule := rule.MakeRule()
		switch rule.Outbound {
		case "bypass":
			routeRule.Outbound = OutboundBypassTag
		case "block":
			routeRule.Outbound = OutboundBlockTag
		case "proxy":
			routeRule.Outbound = OutboundMainProxyTag
		}

		if routeRule.IsValid() {
			routeRules = append(
				routeRules,
				option.Rule{
					Type:           C.RuleTypeDefault,
					DefaultOptions: routeRule,
				},
			)
		}

		dnsRule := rule.MakeDNSRule()
		switch rule.Outbound {
		case "bypass":
			dnsRule.Server = DNSDirectTag
		case "block":
			dnsRule.Server = DNSBlockTag
			dnsRule.DisableCache = true
		case "proxy":
			if opt.EnableFakeDNS {
				fakeDnsRule := dnsRule
				fakeDnsRule.Server = DNSFakeTag
				fakeDnsRule.Inbound = []string{InboundTUNTag, InboundMixedTag}
				dnsRules = append(dnsRules, fakeDnsRule)
			}
			dnsRule.Server = DNSRemoteTag
		}
		dnsRules = append(dnsRules, dnsRule)
	}

	parsedURL, err := url.Parse(opt.ConnectionTestUrl)
	if err == nil {
		var dnsCPttl uint32 = 3000
		dnsRules = append(dnsRules, option.DefaultDNSRule{
			Domain:       []string{parsedURL.Host},
			Server:       DNSRemoteTag,
			RewriteTTL:   &dnsCPttl,
			DisableCache: false,
		})
	}

	if opt.BlockAds && !isAndroid {
		rulesets = append(rulesets, option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geosite-ads",
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/block/geosite-category-ads-all.srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		})
		rulesets = append(rulesets, option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geosite-malware",
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/block/geosite-malware.srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		})
		rulesets = append(rulesets, option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geosite-phishing",
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/block/geosite-phishing.srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		})
		rulesets = append(rulesets, option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geosite-cryptominers",
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/block/geosite-cryptominers.srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		})
		rulesets = append(rulesets, option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geoip-phishing",
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/block/geoip-phishing.srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		})
		rulesets = append(rulesets, option.RuleSet{
			Type:   C.RuleSetTypeRemote,
			Tag:    "geoip-malware",
			Format: C.RuleSetFormatBinary,
			RemoteOptions: option.RemoteRuleSet{
				URL:            "https://raw.githubusercontent.com/hiddify/hiddify-geo/rule-set/block/geoip-malware.srs",
				UpdateInterval: option.Duration(5 * time.Hour * 24),
			},
		})

		routeRules = append(routeRules, option.Rule{
			Type: C.RuleTypeDefault,
			DefaultOptions: option.DefaultRule{
				RuleSet: []string{
					"geosite-ads",
					"geosite-malware",
					"geosite-phishing",
					"geosite-cryptominers",
					"geoip-malware",
					"geoip-phishing",
				},
				Outbound: OutboundBlockTag,
			},
		})
		dnsRules = append(dnsRules, option.DefaultDNSRule{
			RuleSet: []string{
				"geosite-ads",
				"geosite-malware",
				"geosite-phishing",
				"geosite-cryptominers",
				"geoip-malware",
				"geoip-phishing",
			},
			Server: DNSBlockTag,
			//		DisableCache: true,
		})

	}
	if routeRegion != "other" {
		if strings.EqualFold(routeRegion, "cn") {
			// geosite-cn includes legacy google-cn static/auth domains (such as
			// www.gstatic.com, ssl.gstatic.com, fonts.googleapis.com, recaptcha.net,
			// ocsp.pki.goog) that fail or reset when routed direct in mainland China,
			// breaking Google Sign-In (accounts.google.com) and reCAPTCHA.
			// Force these domains via proxy & remote DNS before CN direct rules
			// (user custom rules above still take precedence).
			cnForceProxyDomains := []string{
				"gstatic.com",
				"googleapis.com",
				"google.com",
				"recaptcha.net",
				"pki.goog",
			}
			routeRules = append(routeRules, option.Rule{
				Type: C.RuleTypeDefault,
				DefaultOptions: option.DefaultRule{
					DomainSuffix: cnForceProxyDomains,
					Outbound:     OutboundMainProxyTag,
				},
			})
			if opt.EnableFakeDNS {
				dnsRules = append(dnsRules, option.DefaultDNSRule{
					DomainSuffix: cnForceProxyDomains,
					Inbound:      []string{InboundTUNTag, InboundMixedTag},
					Server:       DNSFakeTag,
				})
			}
			dnsRules = append(dnsRules, option.DefaultDNSRule{
				DomainSuffix: cnForceProxyDomains,
				Server:       DNSRemoteTag,
			})
		}

		dnsRules = append(dnsRules, option.DefaultDNSRule{
			DomainSuffix: []string{"." + routeRegion},
			Server:       DNSDirectTag,
		})
		routeRules = append(routeRules, option.Rule{
			Type: C.RuleTypeDefault,
			DefaultOptions: option.DefaultRule{
				DomainSuffix: []string{"." + routeRegion},
				Outbound:     OutboundDirectTag,
			},
		})
		dnsRules = append(dnsRules, option.DefaultDNSRule{
			RuleSet: []string{
				"geosite-" + routeRegion,
			},
			Server: DNSDirectTag,
		})

		rulesets = appendRegionRuleSets(rulesets, routeRegion, isAndroid)

		routeRules = append(routeRules, option.Rule{
			Type: C.RuleTypeDefault,
			DefaultOptions: option.DefaultRule{
				RuleSet: []string{
					"geosite-" + routeRegion,
					"geoip-" + routeRegion,
				},
				Outbound: OutboundDirectTag,
			},
		})

	}

	if opt.EnableTun && runtime.GOOS == "windows" {
		ncsiDomains := []string{
			"www.msftconnecttest.com",
			"dns.msftncsi.com",
			"www.msftncsi.com",
			"ipv6.msftconnecttest.com",
		}
		dnsRules = append(dnsRules, option.DefaultDNSRule{
			Domain: ncsiDomains,
			Server: DNSDirectTag,
		})
		routeRules = append(routeRules, option.Rule{
			Type: C.RuleTypeDefault,
			DefaultOptions: option.DefaultRule{
				Domain:   ncsiDomains,
				Outbound: OutboundDirectTag,
			},
		})
	}

	options.Route = &option.RouteOptions{
		Rules:               routeRules,
		Final:               OutboundMainProxyTag,
		AutoDetectInterface: true,
		OverrideAndroidVPN:  true,
		RuleSet:             rulesets,
		// GeoIP: &option.GeoIPOptions{
		// 	Path: opt.GeoIPPath,
		// },
		// Geosite: &option.GeositeOptions{
		// 	Path: opt.GeoSitePath,
		// },
	}
	// When regional split-routing is active (e.g. Region = "cn"), split DNS
	// routing MUST remain enabled; otherwise all domestic domains fall through
	// to dns-remote (1.1.1.1 over proxy), returning overseas CDN IPs that get
	// dialed direct from China and timing out domestic backends (e.g. Youdao/Douyin).
	if opt.EnableDNSRouting || routeRegion != "other" {
		for _, dnsRule := range dnsRules {
			if dnsRule.IsValid() {
				options.DNS.Rules = append(
					options.DNS.Rules,
					option.DNSRule{
						Type:           C.RuleTypeDefault,
						DefaultOptions: dnsRule,
					},
				)
			}
		}
	}
}

func patchHiddifyWarpFromConfig(out option.Outbound, opt HiddifyOptions) option.Outbound {
	if opt.Warp.EnableWarp && opt.Warp.Mode == "proxy_over_warp" {
		if out.DirectOptions.Detour == "" {
			out.DirectOptions.Detour = "Hiddify Warp ✅"
		}
		if out.HTTPOptions.Detour == "" {
			out.HTTPOptions.Detour = "Hiddify Warp ✅"
		}
		if out.Hysteria2Options.Detour == "" {
			out.Hysteria2Options.Detour = "Hiddify Warp ✅"
		}
		if out.HysteriaOptions.Detour == "" {
			out.HysteriaOptions.Detour = "Hiddify Warp ✅"
		}
		if out.SSHOptions.Detour == "" {
			out.SSHOptions.Detour = "Hiddify Warp ✅"
		}
		if out.ShadowTLSOptions.Detour == "" {
			out.ShadowTLSOptions.Detour = "Hiddify Warp ✅"
		}
		if out.ShadowsocksOptions.Detour == "" {
			out.ShadowsocksOptions.Detour = "Hiddify Warp ✅"
		}
		if out.ShadowsocksROptions.Detour == "" {
			out.ShadowsocksROptions.Detour = "Hiddify Warp ✅"
		}
		if out.SocksOptions.Detour == "" {
			out.SocksOptions.Detour = "Hiddify Warp ✅"
		}
		if out.TUICOptions.Detour == "" {
			out.TUICOptions.Detour = "Hiddify Warp ✅"
		}
		if out.TorOptions.Detour == "" {
			out.TorOptions.Detour = "Hiddify Warp ✅"
		}
		if out.TrojanOptions.Detour == "" {
			out.TrojanOptions.Detour = "Hiddify Warp ✅"
		}
		if out.VLESSOptions.Detour == "" {
			out.VLESSOptions.Detour = "Hiddify Warp ✅"
		}
		if out.VMessOptions.Detour == "" {
			out.VMessOptions.Detour = "Hiddify Warp ✅"
		}
		if out.WireGuardOptions.Detour == "" {
			out.WireGuardOptions.Detour = "Hiddify Warp ✅"
		}
	}
	return out
}

func getIPs(domains []string) []string {
	res := []string{}
	for _, d := range domains {
		ips, err := net.LookupHost(d)
		if err != nil {
			continue
		}
		for _, ip := range ips {
			if !strings.HasPrefix(ip, "10.") {
				res = append(res, ip)
			}
		}
	}
	return res
}

func isBlockedDomain(domain string) bool {
	if strings.HasPrefix("full:", domain) {
		return false
	}
	ips, err := net.LookupHost(domain)
	if err != nil {
		// fmt.Println(err)
		return true
	}

	// Print the IP addresses associated with the domain
	fmt.Printf("IP addresses for %s:\n", domain)
	for _, ip := range ips {
		if strings.HasPrefix(ip, "10.") {
			return true
		}
	}
	return false
}

func removeDuplicateStr(strSlice []string) []string {
	allKeys := make(map[string]bool)
	list := []string{}
	for _, item := range strSlice {
		if _, value := allKeys[item]; !value {
			allKeys[item] = true
			list = append(list, item)
		}
	}
	return list
}

func generateRandomString(length int) string {
	// Determine the number of bytes needed
	bytesNeeded := (length*6 + 7) / 8

	// Generate random bytes
	randomBytes := make([]byte, bytesNeeded)
	_, err := rand.Read(randomBytes)
	if err != nil {
		return "hiddify"
	}

	// Encode random bytes to base64
	randomString := base64.URLEncoding.EncodeToString(randomBytes)

	// Trim padding characters and return the string
	return randomString[:length]
}
