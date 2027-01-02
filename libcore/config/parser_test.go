package config

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sagernet/sing-box/option"
)

func TestParseAnyTLSLink(t *testing.T) {
	link := "anytls://OPzNxfEQjB@txany.ssrr.today:52978?security=tls&sni=txany.ssrr.today#anytls-52978"
	out, err := ParseConfigContent(link, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("Failed to unmarshal output: %v", err)
	}

	outbounds, ok := parsed["outbounds"].([]interface{})
	if !ok || len(outbounds) == 0 {
		t.Fatalf("No outbounds in result: %s", string(out))
	}

	found := false
	for _, o := range outbounds {
		om, ok := o.(map[string]interface{})
		if !ok {
			continue
		}
		if om["type"] == "anytls" {
			found = true
			if om["server"] != "txany.ssrr.today" {
				t.Errorf("expected server txany.ssrr.today, got %v", om["server"])
			}
			if om["password"] != "OPzNxfEQjB" {
				t.Errorf("expected password OPzNxfEQjB, got %v", om["password"])
			}
			tlsObj, ok := om["tls"].(map[string]interface{})
			if !ok || tlsObj["server_name"] != "txany.ssrr.today" {
				t.Errorf("expected tls server_name txany.ssrr.today, got %v", om["tls"])
			}
		}
	}
	if !found {
		t.Errorf("anytls outbound not found in output: %s", string(out))
	}
}

func TestParseAnyTLSBase64(t *testing.T) {
	b64 := "YW55dGxzOi8veXl2VWJ0S01ZYUB0eGFueS5zc3JyLnRvZGF5OjUyOTc4P3NlY3VyaXR5PXRscyZzbmk9dHhhbnkuc3Nyci50b2RheSNhbnl0bHMtNTI5Nzg="
	out, err := ParseConfigContent(b64, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}

	if !strings.Contains(string(out), "anytls") {
		t.Errorf("expected anytls in output, got: %s", string(out))
	}
}

func TestParseAnyTLSJson(t *testing.T) {
	jsonContent := `{
  "outbounds": [
    {
      "password": "OPzNxfEQjB",
      "server": "txany.ssrr.today",
      "server_port": 52978,
      "tag": "anytls-52978",
      "tls": {
        "enabled": true,
        "server_name": "txany.ssrr.today"
      },
      "type": "anytls"
    }
  ]
}`
	out, err := ParseConfigContent(jsonContent, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}

	if !strings.Contains(string(out), "anytls-52978") {
		t.Errorf("expected anytls-52978 in output, got: %s", string(out))
	}
}

func TestBuildConfigSimulation(t *testing.T) {
	vmessLink := "vmess://eyJhZGQiOiIxLjEuMS4xIiwiYWlkIjowLCJob3N0IjoiIiwiaWQiOiIwYzA5MTdmNC04NGYwLTRkN2ItOTUwZi03Njc5N2FjYzE2YTciLCJuZXQiOiJ0Y3AiLCJwYXRoIjoiIiwicG9ydCI6NDQzLCJwcyI6InRlc3Qtdm1lc3MiLCJzY3kiOiJhdXRvIiwic25pIjoiIiwidGxzIjoiIiwidHlwZSI6Im5vbmUiLCJ2IjoyfQ=="
	out, err := ParseConfigContent(vmessLink, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}
	var opt option.Options
	if err := opt.UnmarshalJSON(out); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}

	hOptions := HiddifyOptions{
		Region: "other",
		InboundOptions: InboundOptions{
			EnableTun: true,
		},
		URLTestOptions: URLTestOptions{
			ConnectionTestUrl: "http://cp.cloudflare.com/",
		},
	}
	res, err := BuildConfigJson(hOptions, opt)
	if err != nil {
		t.Fatalf("BuildConfigJson failed: %v", err)
	}
	t.Logf("Generated Config:\n%s", res)
}

func TestBuildConfigTunNCSI(t *testing.T) {
	vmessLink := "vmess://eyJhZGQiOiIxLjEuMS4xIiwiYWlkIjowLCJob3N0IjoiIiwiaWQiOiIwYzA5MTdmNC04NGYwLTRkN2ItOTUwZi03Njc5N2FjYzE2YTciLCJuZXQiOiJ0Y3AiLCJwYXRoIjoiIiwicG9ydCI6NDQzLCJwcyI6InRlc3Qtdm1lc3MiLCJzY3kiOiJhdXRvIiwic25pIjoiIiwidGxzIjoiIiwidHlwZSI6Im5vbmUiLCJ2IjoyfQ=="
	out, err := ParseConfigContent(vmessLink, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}
	var opt option.Options
	if err := opt.UnmarshalJSON(out); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}

	hOptions := *DefaultHiddifyOptions()
	hOptions.Region = "cn"
	hOptions.InboundOptions.EnableTun = true
	hOptions.DNSOptions.EnableDNSRouting = true

	res, err := BuildConfigJson(hOptions, opt)
	if err != nil {
		t.Fatalf("BuildConfigJson failed: %v", err)
	}
	if !strings.Contains(res, "www.msftconnecttest.com") || !strings.Contains(res, "dns.msftncsi.com") {
		t.Fatalf("expected Windows NCSI domains in generated config, got:\n%s", res)
	}
}

func TestParseTsubasaLink(t *testing.T) {
	link := "tsubasa://9NhKSr3EPyitX9F4VgCFwkfnb2BHtfbB@136.0.197.220:15300?obfs=tls#VPS-136"
	out, err := ParseConfigContent(link, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("Failed to unmarshal output: %v", err)
	}

	outbounds, ok := parsed["outbounds"].([]interface{})
	if !ok || len(outbounds) == 0 {
		t.Fatalf("No outbounds in result: %s", string(out))
	}

	found := false
	for _, o := range outbounds {
		om, ok := o.(map[string]interface{})
		if !ok {
			continue
		}
		if om["type"] == "tsubasa" {
			found = true
			if om["server"] != "136.0.197.220" {
				t.Errorf("expected server 136.0.197.220, got %v", om["server"])
			}
			if om["server_port"] != float64(15300) {
				t.Errorf("expected server_port 15300, got %v", om["server_port"])
			}
			if om["password"] != "9NhKSr3EPyitX9F4VgCFwkfnb2BHtfbB" {
				t.Errorf("expected password preserved, got %v", om["password"])
			}
			if om["transport"] != "udp" {
				t.Errorf("expected transport udp, got %v", om["transport"])
			}
			if om["obfs"] != true {
				t.Errorf("expected obfs=true, got %v", om["obfs"])
			}
			if om["obfs_prefix"] != "tls" {
				t.Errorf("expected obfs_prefix=tls, got %v", om["obfs_prefix"])
			}
			tag, _ := om["tag"].(string)
			if !strings.Contains(tag, "VPS-136") {
				t.Errorf("expected tag containing VPS-136, got %q", tag)
			}
		}
	}
	if !found {
		t.Fatalf("tsubasa outbound not found in output: %s", string(out))
	}

	// Verify full Hiddify config generation (TUN + CN routing + DNS) succeeds
	var opt option.Options
	if err := opt.UnmarshalJSON(out); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}
	hOptions := *DefaultHiddifyOptions()
	hOptions.Region = "cn"
	hOptions.InboundOptions.EnableTun = true
	hOptions.DNSOptions.EnableDNSRouting = true
	res, err := BuildConfigJson(hOptions, opt)
	if err != nil {
		t.Fatalf("BuildConfigJson failed: %v", err)
	}
	if !strings.Contains(res, `"type": "tsubasa"`) || !strings.Contains(res, `"obfs_prefix": "tls"`) {
		t.Fatalf("generated config missing tsubasa outbound:\n%s", res)
	}
}

func TestParseTsubasaBase64AndVariants(t *testing.T) {
	// Base64 of: tsubasa://9NhKSr3EPyitX9F4VgCFwkfnb2BHtfbB@136.0.197.220:15300?obfs=tls#VPS-136
	b64 := "dHN1YmFzYTovLzlOaEtTcjNFUHlpdFg5RjRWZ0NGd2tmbmIyQkh0ZmJCQDEzNi4wLjE5Ny4yMjA6MTUzMDA/b2Jmcz10bHMjVlBTLTEzNg=="
	out, err := ParseConfigContent(b64, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent base64 failed: %v", err)
	}
	if !strings.Contains(string(out), `"type": "tsubasa"`) {
		t.Fatalf("expected tsubasa in base64 output, got: %s", string(out))
	}

	// Multi-line subscription with tcp+sni, look=quic, via relay
	multi := strings.Join([]string{
		"tsubasa://pass1@example.com:443?transport=tcp&sni=example.com#TCP-Node",
		"tsubasa://pass2@1.2.3.4:443?look=quic&sni=www.example.com#QUIC-Look",
		"tsubasa://pass3@5.6.7.8:15300?obfs=tls&via=relaypass#Via-Node",
	}, "\n")
	out2, err := ParseConfigContent(multi, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent variants failed: %v", err)
	}
	s := string(out2)
	for _, want := range []string{`"transport": "tcp"`, `"look": "quic"`, `"via": "relaypass"`} {
		if !strings.Contains(s, want) {
			t.Errorf("expected %s in output:\n%s", want, s)
		}
	}
}

func TestParseTsubasa3xUIFormats(t *testing.T) {
	links := []struct {
		uri       string
		server    string
		port      uint16
		transport string
		obfs      bool
		prefix    string
		look      string
		sni       string
		fec       bool
		tunAddr   string
	}{
		{
			uri:       "tsubasa://9NhKSr3EPyitX9F4VgCFwkfnb2BHtfbB@136.0.197.220:15300?obfs=tls#VPS-136",
			server:    "136.0.197.220",
			port:      15300,
			transport: "udp",
			obfs:      true,
			prefix:    "tls",
		},
		{
			uri:       "tsubasa://awrBQNZx7LsQsWa4@lax1.vltoday.uk:48365?ip=10.9.0.2&fec=1&obfs=1&streams=1#LAX1%3A48365-1.20",
			server:    "lax1.vltoday.uk",
			port:      48365,
			transport: "udp",
			obfs:      true,
			prefix:    "none",
			fec:       true,
			tunAddr:   "10.9.0.2",
		},
		{
			uri:       "tsubasa://awrBQNZx7LsQsWa4@lax1.vltoday.uk:48365?ip=10.9.0.2&fec=1&obfs=1&streams=1&transport=auto#LAX1%3A48365-1.20",
			server:    "lax1.vltoday.uk",
			port:      48365,
			transport: "auto",
			obfs:      true,
			prefix:    "none",
			fec:       true,
			tunAddr:   "10.9.0.2",
		},
		{
			uri:       "tsubasa://awrBQNZx7LsQsWa4@lax1.vltoday.uk:48365?ip=10.9.0.2&fec=1&look=quic&sni=www.cisco.com&streams=1#LAX1%3A48365-1.20",
			server:    "lax1.vltoday.uk",
			port:      48365,
			transport: "udp",
			obfs:      false,
			look:      "quic",
			sni:       "www.cisco.com",
			fec:       true,
			tunAddr:   "10.9.0.2",
		},
	}

	for i, tc := range links {
		out, err := ParseConfigContent(tc.uri, true, nil, false)
		if err != nil {
			t.Fatalf("case %d (%s): ParseConfigContent failed: %v", i, tc.uri, err)
		}
		var opt option.Options
		if err := opt.UnmarshalJSON(out); err != nil {
			t.Fatalf("case %d: UnmarshalJSON failed: %v", i, err)
		}
		var found *option.TsubasaOutboundOptions
		for idx := range opt.Outbounds {
			if opt.Outbounds[idx].Type == "tsubasa" {
				found = &opt.Outbounds[idx].TsubasaOptions
				break
			}
		}
		if found == nil {
			t.Fatalf("case %d: no tsubasa outbound in %s", i, string(out))
		}
		if found.Server != tc.server || found.ServerPort != tc.port {
			t.Errorf("case %d: server=%s:%d, want %s:%d", i, found.Server, found.ServerPort, tc.server, tc.port)
		}
		if found.Transport != tc.transport {
			t.Errorf("case %d: transport=%q, want %q", i, found.Transport, tc.transport)
		}
		if found.Obfs != tc.obfs || found.ObfsPrefix != tc.prefix {
			t.Errorf("case %d: obfs=%v prefix=%q, want %v %q", i, found.Obfs, found.ObfsPrefix, tc.obfs, tc.prefix)
		}
		if found.Look != tc.look || found.SNI != tc.sni {
			t.Errorf("case %d: look=%q sni=%q, want %q %q", i, found.Look, found.SNI, tc.look, tc.sni)
		}
		if found.FEC != tc.fec {
			t.Errorf("case %d: fec=%v, want %v", i, found.FEC, tc.fec)
		}
		if found.TunAddress != tc.tunAddr {
			t.Errorf("case %d: tun_address=%q, want %q", i, found.TunAddress, tc.tunAddr)
		}

		hOptions := *DefaultHiddifyOptions()
		hOptions.Region = "cn"
		hOptions.InboundOptions.EnableTun = true
		hOptions.DNSOptions.EnableDNSRouting = true
		if _, err := BuildConfigJson(hOptions, opt); err != nil {
			t.Fatalf("case %d: BuildConfigJson failed: %v", i, err)
		}
	}
}

func TestParseTsubasa310LinkFormats(t *testing.T) {
	// tsubasa-tun 310.34 -link formats: dual-stack IPv4+IPv6, -multi network CIDR, ip=none, and 310.29+ tunables
	uri := "tsubasa://peerpass@example.com:15300?ip=10.9.0.5/24,fd09::5/64&obfs=tls&reorder-depth=512&reorder-hold=60ms&conn-window=16M&hop=5m#Peer-310"
	out, err := ParseConfigContent(uri, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}
	var opt option.Options
	if err := opt.UnmarshalJSON(out); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}
	found := opt.Outbounds[0].TsubasaOptions
	if found.TunAddress != "10.9.0.5/24,fd09::5/64" {
		t.Errorf("expected dual-stack tun_address, got %q", found.TunAddress)
	}
	if found.ReorderDepth != 512 {
		t.Errorf("expected reorder_depth=512, got %d", found.ReorderDepth)
	}
	if found.ConnWindow != 16<<20 {
		t.Errorf("expected conn_window=16MiB, got %d", found.ConnWindow)
	}
	if found.Hop == 0 || found.ReorderHold == 0 {
		t.Errorf("expected non-zero hop/reorder_hold, got hop=%v hold=%v", found.Hop, found.ReorderHold)
	}

	// -multi -link emits network address 10.9.0.0/24; stream-only peer uses ip=none
	for _, u := range []string{
		"tsubasa://multipass@1.2.3.4:15300?ip=10.9.0.0/24&obfs=tls#Multi",
		"tsubasa://streampass@1.2.3.4:15300?ip=none&obfs=tls#StreamOnly",
	} {
		out2, err := ParseConfigContent(u, true, nil, false)
		if err != nil {
			t.Fatalf("ParseConfigContent(%q) failed: %v", u, err)
		}
		var o2 option.Options
		if err := o2.UnmarshalJSON(out2); err != nil {
			t.Fatalf("UnmarshalJSON(%q) failed: %v", u, err)
		}
		hOptions := *DefaultHiddifyOptions()
		if _, err := BuildConfigJson(hOptions, o2); err != nil {
			t.Fatalf("BuildConfigJson(%q) failed: %v", u, err)
		}
	}
}

func TestCNRegionForcesGoogleProxyAndAvoidsGeoIPInDNS(t *testing.T) {
	vmessLink := "vmess://eyJ2IjoiMiIsInBzIjoidGVzdCIsImFkZCI6IjEuMS4xLjEiLCJwb3J0IjoiNDQzIiwiaWQiOiIwMDAwMDAwMC0wMDAwLTAwMDAtMDAwMC0wMDAwMDAwMDAwMDAiLCJhaWQiOiIwIiwibmV0IjoidGNwIiwidHlwZSI6Im5vbmUiLCJob3N0IjoiIiwicGF0aCI6IiIsInRscyI6InRscyJ9"
	out, err := ParseConfigContent(vmessLink, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}
	var input option.Options
	if err := input.UnmarshalJSON(out); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}

	hOptions := *DefaultHiddifyOptions()
	hOptions.Region = "cn"
	hOptions.InboundOptions.EnableTun = true
	hOptions.DNSOptions.EnableDNSRouting = true

	built, err := BuildConfig(hOptions, input)
	if err != nil {
		t.Fatalf("BuildConfig failed: %v", err)
	}

	// 1. Verify route rules place Google/gstatic/googleapis/recaptcha/pki.goog proxy rule BEFORE geosite-cn/geoip-cn direct rule.
	proxyIdx := -1
	cnDirectIdx := -1
	requiredDomains := []string{"gstatic.com", "googleapis.com", "google.com", "recaptcha.net", "pki.goog"}
	for i, r := range built.Route.Rules {
		d := r.DefaultOptions
		if d.Outbound == OutboundMainProxyTag && len(d.DomainSuffix) > 0 {
			hasAll := true
			for _, want := range requiredDomains {
				found := false
				for _, got := range d.DomainSuffix {
					if got == want {
						found = true
						break
					}
				}
				if !found {
					hasAll = false
					break
				}
			}
			if hasAll && proxyIdx == -1 {
				proxyIdx = i
			}
		}
		if d.Outbound == OutboundDirectTag {
			for _, rs := range d.RuleSet {
				if rs == "geosite-cn" || rs == "geoip-cn" {
					if cnDirectIdx == -1 {
						cnDirectIdx = i
					}
				}
			}
		}
	}
	if proxyIdx == -1 {
		t.Fatalf("expected CN Google force-proxy route rule to be present")
	}
	if cnDirectIdx == -1 {
		t.Fatalf("expected CN direct rule_set route rule to be present")
	}
	if proxyIdx >= cnDirectIdx {
		t.Fatalf("expected Google force-proxy route rule (idx %d) before CN direct rule (idx %d)", proxyIdx, cnDirectIdx)
	}

	// 2. Verify DNS rules place Google remote-DNS rule BEFORE geosite-cn direct-DNS rule,
	//    and NEVER include geoip-cn in DNS rules (which causes all domains to query 223.5.5.5 first).
	dnsProxyIdx := -1
	dnsCNIdx := -1
	for i, r := range built.DNS.Rules {
		d := r.DefaultOptions
		for _, rs := range d.RuleSet {
			if rs == "geoip-cn" {
				t.Fatalf("DNS rule[%d] must not include geoip-cn (causes DNS leak and Google CN IP poisoning)", i)
			}
			if rs == "geosite-cn" && d.Server == DNSDirectTag && dnsCNIdx == -1 {
				dnsCNIdx = i
			}
		}
		if d.Server == DNSRemoteTag && len(d.DomainSuffix) > 0 {
			for _, got := range d.DomainSuffix {
				if got == "gstatic.com" {
					dnsProxyIdx = i
					break
				}
			}
		}
	}
	if dnsProxyIdx == -1 {
		t.Fatalf("expected CN Google remote-DNS rule to be present")
	}
	if dnsCNIdx == -1 {
		t.Fatalf("expected geosite-cn direct-DNS rule to be present")
	}
	if dnsProxyIdx >= dnsCNIdx {
		t.Fatalf("expected Google remote-DNS rule (idx %d) before geosite-cn DNS rule (idx %d)", dnsProxyIdx, dnsCNIdx)
	}

	// 3. Verify custom user rules still precede built-in CN Google proxy rules.
	hOptionsWithCustom := hOptions
	hOptionsWithCustom.Rules = []Rule{
		{Domains: "full:dl.google.com", Outbound: "bypass"},
	}
	builtCustom, err := BuildConfig(hOptionsWithCustom, input)
	if err != nil {
		t.Fatalf("BuildConfig with custom rule failed: %v", err)
	}
	customIdx := -1
	googleIdx := -1
	for i, r := range builtCustom.Route.Rules {
		d := r.DefaultOptions
		if d.Outbound == OutboundBypassTag && len(d.Domain) == 1 && d.Domain[0] == "dl.google.com" {
			customIdx = i
		}
		if d.Outbound == OutboundMainProxyTag && len(d.DomainSuffix) > 0 && googleIdx == -1 {
			for _, got := range d.DomainSuffix {
				if got == "google.com" {
					googleIdx = i
					break
				}
			}
		}
	}
	if customIdx == -1 || googleIdx == -1 || customIdx >= googleIdx {
		t.Fatalf("expected custom bypass rule (idx %d) before built-in Google proxy rule (idx %d)", customIdx, googleIdx)
	}

	// 4. Verify CN split-DNS rules are still emitted even when EnableDNSRouting is false
	//    (protects existing users with stale enable-dns-routing=false in shared_preferences).
	hOptionsStale := hOptions
	hOptionsStale.DNSOptions.EnableDNSRouting = false
	builtStale, err := BuildConfig(hOptionsStale, input)
	if err != nil {
		t.Fatalf("BuildConfig with EnableDNSRouting=false failed: %v", err)
	}
	hasGeositeCNDNS := false
	hasType65Block := false
	for _, r := range builtStale.DNS.Rules {
		d := r.DefaultOptions
		for _, rs := range d.RuleSet {
			if rs == "geosite-cn" && d.Server == DNSDirectTag {
				hasGeositeCNDNS = true
			}
		}
		for _, qt := range d.QueryType {
			if qt == option.DNSQueryType(65) && d.Server == DNSBlockTag {
				hasType65Block = true
			}
		}
	}
	if !hasGeositeCNDNS {
		t.Fatalf("expected geosite-cn -> dns-direct DNS rule even when EnableDNSRouting=false in CN region")
	}
	if !hasType65Block {
		t.Fatalf("expected QueryType 65 block DNS rule even when EnableDNSRouting=false in CN region")
	}
}

func TestECHOutboundDirectDoHAndInboundScopedType65Block(t *testing.T) {
	rawSub := `{
	  "outbounds": [
	    {
	      "type": "vless",
	      "tag": "CF-ECH-WS",
	      "server": "store.ubi.com",
	      "server_port": 443,
	      "uuid": "3dfc84e2-58ed-4f78-8010-a1888908f7d9",
	      "packet_encoding": "xudp",
	      "tls": {
	        "enabled": true,
	        "insecure": false,
	        "server_name": "cfcol1.vltoday.uk",
	        "ech": {
	          "enabled": true
	        }
	      },
	      "transport": {
	        "type": "ws",
	        "path": "/",
	        "headers": {
	          "Host": "cfcol1.vltoday.uk"
	        }
	      }
	    }
	  ]
	}`

	out, err := ParseConfigContent(rawSub, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}
	var input option.Options
	if err := input.UnmarshalJSON(out); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}

	hOptions := *DefaultHiddifyOptions()
	hOptions.Region = "cn"
	hOptions.DNSOptions.DirectDnsAddress = "udp://223.5.5.5"
	hOptions.DNSOptions.EnableDNSRouting = true

	built, err := BuildConfig(hOptions, input)
	if err != nil {
		t.Fatalf("BuildConfig failed: %v", err)
	}

	// 1. Verify dns-ech server uses direct DoH (https://223.5.5.5/dns-query)
	hasECHServer := false
	for _, s := range built.DNS.Servers {
		if s.Tag == DNSECHTag && s.Address == "https://223.5.5.5/dns-query" && s.Detour == OutboundDirectTag {
			hasECHServer = true
			break
		}
	}
	if !hasECHServer {
		t.Fatalf("expected direct DoH server %q for CN ECH lookup, got servers: %+v", DNSECHTag, built.DNS.Servers)
	}

	// 2. Verify top-priority DNS rule routes cfcol1.vltoday.uk Type 65 to dns-ech BEFORE any block rule
	echRuleIdx := -1
	type65BlockIdx := -1
	for i, r := range built.DNS.Rules {
		d := r.DefaultOptions
		isType65 := false
		for _, qt := range d.QueryType {
			if qt == option.DNSQueryType(65) {
				isType65 = true
				break
			}
		}
		if isType65 && d.Server == DNSECHTag {
			for _, dom := range d.Domain {
				if dom == "cfcol1.vltoday.uk" {
					echRuleIdx = i
				}
			}
		}
		if isType65 && d.Server == DNSBlockTag {
			type65BlockIdx = i
			if len(d.Inbound) == 0 {
				t.Fatalf("QueryType 65 block rule must be scoped to client inbounds so internal ECH lookup is not blocked")
			}
		}
	}
	if echRuleIdx == -1 {
		t.Fatalf("expected ECH Type 65 DNS rule for cfcol1.vltoday.uk -> %s", DNSECHTag)
	}
	if type65BlockIdx == -1 || echRuleIdx >= type65BlockIdx {
		t.Fatalf("expected ECH Type 65 rule (idx %d) before client Type 65 block rule (idx %d)", echRuleIdx, type65BlockIdx)
	}
}

func TestParseVlessXhttpReality(t *testing.T) {
	uri := "vless://20c5b950-54cb-4e96-8875-91090bb242b4@lax1.vltoday.uk:22802?type=xhttp&encryption=none&path=%2F154j&host=lax1.vltoday.uk&mode=auto&security=reality&pbk=KK0EJYWGolH8tWDi_cxptquExGCPdv5d17FBLUCONBA&fp=chrome&sni=www.intel.com&sid=be8758f6f2&spx=%2F#LAX1%3A22802-2.2"
	out, err := ParseConfigContent(uri, true, nil, false)
	if err != nil {
		t.Fatalf("ParseConfigContent failed: %v", err)
	}
	var opt option.Options
	if err := opt.UnmarshalJSON(out); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}
	if len(opt.Outbounds) == 0 {
		t.Fatalf("expected at least 1 outbound")
	}
	vless := opt.Outbounds[0].VLESSOptions
	if vless.Server != "lax1.vltoday.uk" || vless.ServerPort != 22802 {
		t.Fatalf("unexpected server: %s:%d", vless.Server, vless.ServerPort)
	}
	if vless.Transport == nil || vless.Transport.Type != "xhttp" {
		t.Fatalf("expected xhttp transport, got %+v", vless.Transport)
	}
	xhttp := vless.Transport.XHTTPOptions
	if xhttp.Host != "lax1.vltoday.uk" || xhttp.Path != "/154j" || xhttp.Mode != "auto" {
		t.Fatalf("unexpected xhttp options: %+v", xhttp)
	}
	if vless.TLS == nil || vless.TLS.Reality == nil || !vless.TLS.Reality.Enabled {
		t.Fatalf("expected reality enabled, got %+v", vless.TLS)
	}
	hOptions := *DefaultHiddifyOptions()
	if _, err := BuildConfigJson(hOptions, opt); err != nil {
		t.Fatalf("BuildConfigJson failed: %v", err)
	}
}
