package option

type TsubasaOutboundOptions struct {
	DialerOptions
	ServerOptions
	Password   string      `json:"password"`
	Transport  string      `json:"transport,omitempty"`
	Obfs       bool        `json:"obfs,omitempty"`
	ObfsPrefix string      `json:"obfs_prefix,omitempty"`
	SNI        string      `json:"sni,omitempty"`
	Insecure   bool        `json:"insecure,omitempty"`
	Look       string      `json:"look,omitempty"`
	Via        string      `json:"via,omitempty"`
	MTU        int         `json:"mtu,omitempty"`
	TunAddress string      `json:"tun_address,omitempty"`
	Paths      int         `json:"paths,omitempty"`
	Keepalive  Duration    `json:"keepalive,omitempty"`
	FEC            bool        `json:"fec,omitempty"`
	CC             bool        `json:"cc,omitempty"`
	DisableStreams bool        `json:"disable_streams,omitempty"`
	MaxRate        string      `json:"max_rate,omitempty"`
	Network        NetworkList `json:"network,omitempty"`
}
