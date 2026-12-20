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
