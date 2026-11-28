//go:build with_utls

package tls

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	mRand "math/rand"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/sagernet/sing-box/option"
	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/debug"
	E "github.com/sagernet/sing/common/exceptions"
	aTLS "github.com/sagernet/sing/common/tls"
	utls "github.com/metacubex/utls"

	"golang.org/x/crypto/hkdf"
	"golang.org/x/net/http2"
)

var _ ConfigCompat = (*RealityClientConfig)(nil)

type RealityClientConfig struct {
	uClient       *UTLSClientConfig
	publicKey     []byte
	shortID       [8]byte
	preferNoMLKEM *atomic.Bool
}

func NewRealityClient(ctx context.Context, serverAddress string, options option.OutboundTLSOptions) (*RealityClientConfig, error) {
	if options.UTLS == nil || !options.UTLS.Enabled {
		return nil, E.New("uTLS is required by reality client")
	}

	uClient, err := NewUTLSClient(ctx, serverAddress, options)
	if err != nil {
		return nil, err
	}

	publicKey, err := base64.RawURLEncoding.DecodeString(options.Reality.PublicKey)
	if err != nil {
		return nil, E.Cause(err, "decode public_key")
	}
	if len(publicKey) != 32 {
		return nil, E.New("invalid public_key")
	}
	var shortID [8]byte
	decodedLen, err := hex.Decode(shortID[:], []byte(options.Reality.ShortID))
	if err != nil {
		return nil, E.Cause(err, "decode short_id")
	}
	if decodedLen > 8 {
		return nil, E.New("invalid short_id")
	}
	return &RealityClientConfig{
		uClient:       uClient,
		publicKey:     publicKey,
		shortID:       shortID,
		preferNoMLKEM: new(atomic.Bool),
	}, nil
}

func (e *RealityClientConfig) ServerName() string {
	return e.uClient.ServerName()
}

func (e *RealityClientConfig) SetServerName(serverName string) {
	e.uClient.SetServerName(serverName)
}

func (e *RealityClientConfig) NextProtos() []string {
	return e.uClient.NextProtos()
}

func (e *RealityClientConfig) SetNextProtos(nextProto []string) {
	e.uClient.SetNextProtos(nextProto)
}

func (e *RealityClientConfig) Config() (*STDConfig, error) {
	return nil, E.New("unsupported usage for reality")
}

func (e *RealityClientConfig) Client(conn net.Conn) (Conn, error) {
	return ClientHandshake(context.Background(), conn, e)
}

func (e *RealityClientConfig) ClientHandshake(ctx context.Context, conn net.Conn) (aTLS.Conn, error) {
	useMLKEM := true
	if e.preferNoMLKEM != nil {
		useMLKEM = !e.preferNoMLKEM.Load()
	}
	return e.clientHandshakeWithMLKEM(ctx, conn, useMLKEM)
}

func (e *RealityClientConfig) preferNoMLKEMState() *atomic.Bool {
	return e.preferNoMLKEM
}

func (e *RealityClientConfig) isRealityVerificationFailed(err error) bool {
	return errors.Is(err, ErrRealityVerificationFailed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF)
}

func isRandomizedClientHelloID(id utls.ClientHelloID) bool {
	return id.Client == utls.HelloRandomized.Client ||
		id.Client == utls.HelloRandomizedALPN.Client ||
		id.Client == utls.HelloRandomizedNoALPN.Client
}

func hasOrderedMLKEMExtensions(extensions []utls.TLSExtension) bool {
	hasCurvesMLKEM := false
	hasKeyShareMLKEM := false
	for _, extension := range extensions {
		if ce, ok := extension.(*utls.SupportedCurvesExtension); ok {
			mlkemIdx := slices.Index(ce.Curves, utls.X25519MLKEM768)
			if mlkemIdx < 0 {
				return false
			}
			x25519Idx := slices.Index(ce.Curves, utls.X25519)
			if x25519Idx >= 0 && mlkemIdx > x25519Idx {
				return false
			}
			hasCurvesMLKEM = true
		}
		if ks, ok := extension.(*utls.KeyShareExtension); ok {
			mlkemIdx := slices.IndexFunc(ks.KeyShares, func(share utls.KeyShare) bool {
				return share.Group == utls.X25519MLKEM768
			})
			if mlkemIdx < 0 {
				return false
			}
			x25519Idx := slices.IndexFunc(ks.KeyShares, func(share utls.KeyShare) bool {
				return share.Group == utls.X25519
			})
			if x25519Idx >= 0 && mlkemIdx > x25519Idx {
				return false
			}
			hasKeyShareMLKEM = true
		}
	}
	return hasCurvesMLKEM && hasKeyShareMLKEM
}

func ensureMLKEMInExtensions(extensions []utls.TLSExtension, nextProtos []string) {
	for _, extension := range extensions {
		switch ext := extension.(type) {
		case *utls.SupportedCurvesExtension:
			ext.Curves = common.Filter(ext.Curves, func(curveID utls.CurveID) bool {
				return curveID != utls.X25519MLKEM768
			})
			insertIdx := slices.Index(ext.Curves, utls.X25519)
			if insertIdx < 0 {
				insertIdx = 0
				for insertIdx < len(ext.Curves) && (ext.Curves[insertIdx]&0x0f0f) == 0x0a0a {
					insertIdx++
				}
			}
			ext.Curves = slices.Insert(ext.Curves, insertIdx, utls.X25519MLKEM768)
		case *utls.KeyShareExtension:
			ext.KeyShares = common.Filter(ext.KeyShares, func(share utls.KeyShare) bool {
				return share.Group != utls.X25519MLKEM768
			})
			insertIdx := slices.IndexFunc(ext.KeyShares, func(share utls.KeyShare) bool {
				return share.Group == utls.X25519
			})
			if insertIdx < 0 {
				insertIdx = 0
				for insertIdx < len(ext.KeyShares) && (uint16(ext.KeyShares[insertIdx].Group)&0x0f0f) == 0x0a0a {
					insertIdx++
				}
			}
			ext.KeyShares = slices.Insert(ext.KeyShares, insertIdx, utls.KeyShare{Group: utls.X25519MLKEM768})
		case *utls.ALPNExtension:
			if len(nextProtos) > 0 {
				ext.AlpnProtocols = nextProtos
			}
		}
	}
}

func stripMLKEMFromExtensions(extensions []utls.TLSExtension, nextProtos []string) {
	for _, extension := range extensions {
		switch ext := extension.(type) {
		case *utls.SupportedCurvesExtension:
			ext.Curves = common.Filter(ext.Curves, func(curveID utls.CurveID) bool {
				return curveID != utls.X25519MLKEM768
			})
			if !slices.Contains(ext.Curves, utls.X25519) {
				insertIdx := 0
				for insertIdx < len(ext.Curves) && (ext.Curves[insertIdx]&0x0f0f) == 0x0a0a {
					insertIdx++
				}
				ext.Curves = slices.Insert(ext.Curves, insertIdx, utls.X25519)
			}
		case *utls.KeyShareExtension:
			ext.KeyShares = common.Filter(ext.KeyShares, func(share utls.KeyShare) bool {
				return share.Group != utls.X25519MLKEM768
			})
			hasNonGrease := slices.ContainsFunc(ext.KeyShares, func(share utls.KeyShare) bool {
				return (uint16(share.Group) & 0x0f0f) != 0x0a0a
			})
			if !hasNonGrease {
				ext.KeyShares = append(ext.KeyShares, utls.KeyShare{Group: utls.X25519})
			}
		case *utls.ALPNExtension:
			if len(nextProtos) > 0 {
				ext.AlpnProtocols = nextProtos
			}
		}
	}
}

func prepareRealityUConn(conn net.Conn, uConfig *utls.Config, id utls.ClientHelloID, useMLKEM bool) (*utls.UConn, error) {
	if id == utls.HelloCustom {
		return nil, E.New("custom uTLS fingerprint is unsupported in reality")
	}

	if !isRandomizedClientHelloID(id) && id != utls.HelloGolang {
		spec, err := utls.UTLSIdToSpec(id)
		if err != nil {
			return nil, err
		}
		if useMLKEM {
			ensureMLKEMInExtensions(spec.Extensions, uConfig.NextProtos)
		} else {
			stripMLKEMFromExtensions(spec.Extensions, uConfig.NextProtos)
		}
		uConn := utls.UClient(conn, uConfig, utls.HelloCustom)
		if err := uConn.ApplyPreset(&spec); err != nil {
			return nil, err
		}
		if err := uConn.BuildHandshakeState(); err != nil {
			return nil, err
		}
		return uConn, nil
	}

	uConn := utls.UClient(conn, uConfig, id)
	if err := uConn.BuildHandshakeState(); err != nil {
		return nil, err
	}
	if useMLKEM && !hasOrderedMLKEMExtensions(uConn.Extensions) {
		hello := uConn.HandshakeState.Hello
		spec := utls.ClientHelloSpec{
			TLSVersMin:         utls.VersionTLS12,
			TLSVersMax:         utls.VersionTLS13,
			CipherSuites:       slices.Clone(hello.CipherSuites),
			CompressionMethods: slices.Clone(hello.CompressionMethods),
			Extensions:         slices.Clone(uConn.Extensions),
		}
		for _, ext := range spec.Extensions {
			if ks, ok := ext.(*utls.KeyShareExtension); ok {
				for i := range ks.KeyShares {
					if (uint16(ks.KeyShares[i].Group) & 0x0f0f) != 0x0a0a {
						ks.KeyShares[i].Data = nil
					}
				}
			}
		}
		ensureMLKEMInExtensions(spec.Extensions, uConfig.NextProtos)
		uConn = utls.UClient(conn, uConfig, utls.HelloCustom)
		if err := uConn.ApplyPreset(&spec); err != nil {
			return nil, err
		}
		if err := uConn.BuildHandshakeState(); err != nil {
			return nil, err
		}
		return uConn, nil
	}

	if !useMLKEM {
		stripMLKEMFromExtensions(uConn.Extensions, uConfig.NextProtos)
		if err := uConn.BuildHandshakeState(); err != nil {
			return nil, err
		}
	} else if len(uConfig.NextProtos) > 0 {
		for _, extension := range uConn.Extensions {
			if alpnExtension, isALPN := extension.(*utls.ALPNExtension); isALPN {
				alpnExtension.AlpnProtocols = uConfig.NextProtos
				break
			}
		}
		if err := uConn.BuildHandshakeState(); err != nil {
			return nil, err
		}
	}
	return uConn, nil
}

func (e *RealityClientConfig) clientHandshakeWithMLKEM(ctx context.Context, conn net.Conn, useMLKEM bool) (aTLS.Conn, error) {
	uConfig := e.uClient.config.Clone()
	verifier := &realityVerifier{
		serverName: e.uClient.ServerName(),
		rootCAs:    uConfig.RootCAs,
	}
	uConfig.InsecureSkipVerify = true
	uConfig.SessionTicketsDisabled = true
	uConfig.VerifyPeerCertificate = verifier.VerifyPeerCertificate
	uConn, err := prepareRealityUConn(conn, uConfig, e.uClient.id, useMLKEM)
	if err != nil {
		return nil, err
	}
	verifier.UConn = uConn

	hello := uConn.HandshakeState.Hello
	hello.SessionId = make([]byte, 32)
	copy(hello.Raw[39:], hello.SessionId)

	var nowTime time.Time
	if uConfig.Time != nil {
		nowTime = uConfig.Time()
	} else {
		nowTime = time.Now()
	}
	binary.BigEndian.PutUint64(hello.SessionId, uint64(nowTime.Unix()))

	hello.SessionId[0] = 1
	hello.SessionId[1] = 8
	hello.SessionId[2] = 1
	binary.BigEndian.PutUint32(hello.SessionId[4:], uint32(time.Now().Unix()))
	copy(hello.SessionId[8:], e.shortID[:])
	if debug.Enabled {
		fmt.Printf("REALITY hello.sessionId[:16]: %v\n", hello.SessionId[:16])
	}
	publicKey, err := ecdh.X25519().NewPublicKey(e.publicKey)
	if err != nil {
		return nil, err
	}
	keyShareKeys := uConn.HandshakeState.State13.KeyShareKeys
	if keyShareKeys == nil {
		return nil, E.New("nil KeyShareKeys")
	}
	ecdheKey := keyShareKeys.Ecdhe
	if ecdheKey == nil {
		ecdheKey = keyShareKeys.MlkemEcdhe
	}
	if ecdheKey == nil {
		return nil, E.New("nil ecdhe_key")
	}
	authKey, err := ecdheKey.ECDH(publicKey)
	if err != nil {
		return nil, err
	}
	if authKey == nil {
		return nil, E.New("nil auth_key")
	}
	verifier.authKey = authKey
	_, err = hkdf.New(sha256.New, authKey, hello.Random[:20], []byte("REALITY")).Read(authKey)
	if err != nil {
		return nil, err
	}
	aesBlock, _ := aes.NewCipher(authKey)
	aesGcmCipher, _ := cipher.NewGCM(aesBlock)
	aesGcmCipher.Seal(hello.SessionId[:0], hello.Random[20:], hello.SessionId[:16], hello.Raw)
	copy(hello.Raw[39:], hello.SessionId)
	if debug.Enabled {
		fmt.Printf("REALITY hello.sessionId: %v\n", hello.SessionId)
		fmt.Printf("REALITY uConn.AuthKey: %v\n", authKey)
	}

	err = uConn.HandshakeContext(ctx)
	if err != nil {
		return nil, err
	}

	if debug.Enabled {
		fmt.Printf("REALITY Conn.Verified: %v\n", verifier.verified)
	}

	if !verifier.verified {
		go realityClientFallback(uConn, e.uClient.ServerName(), e.uClient.id)
		return nil, errors.Join(ErrRealityVerificationFailed)
	}

	return &utlsConnWrapper{uConn}, nil
}

func realityClientFallback(uConn net.Conn, serverName string, fingerprint utls.ClientHelloID) {
	defer uConn.Close()
	client := &http.Client{
		Transport: &http2.Transport{
			DialTLSContext: func(ctx context.Context, network, addr string, config *tls.Config) (net.Conn, error) {
				return uConn, nil
			},
		},
	}
	request, _ := http.NewRequest("GET", "https://"+serverName, nil)
	request.Header.Set("User-Agent", fingerprint.Client)
	request.AddCookie(&http.Cookie{Name: "padding", Value: strings.Repeat("0", mRand.Intn(32)+30)})
	response, err := client.Do(request)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, response.Body)
	response.Body.Close()
}

func (e *RealityClientConfig) SetSessionIDGenerator(generator func(clientHello []byte, sessionID []byte) error) {
	e.uClient.config.SessionIDGenerator = generator
}

func (e *RealityClientConfig) Clone() Config {
	return &RealityClientConfig{
		uClient:       e.uClient.Clone().(*UTLSClientConfig),
		publicKey:     e.publicKey,
		shortID:       e.shortID,
		preferNoMLKEM: e.preferNoMLKEM,
	}
}

type realityVerifier struct {
	*utls.UConn
	serverName string
	rootCAs    *x509.CertPool
	authKey    []byte
	verified   bool
}

func (c *realityVerifier) VerifyPeerCertificate(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
	p, _ := reflect.TypeOf(c.Conn).Elem().FieldByName("peerCertificates")
	certs := *(*([]*x509.Certificate))(unsafe.Pointer(uintptr(unsafe.Pointer(c.Conn)) + p.Offset))
	if len(certs) == 0 {
		return E.New("empty peer certificates")
	}
	if pub, ok := certs[0].PublicKey.(ed25519.PublicKey); ok {
		h := hmac.New(sha512.New, c.authKey)
		h.Write(pub)
		if bytes.Equal(h.Sum(nil), certs[0].Signature) {
			c.verified = true
			return nil
		}
	}
	opts := x509.VerifyOptions{
		DNSName:       c.serverName,
		Roots:         c.rootCAs,
		Intermediates: x509.NewCertPool(),
	}
	for _, cert := range certs[1:] {
		opts.Intermediates.AddCert(cert)
	}
	if _, err := certs[0].Verify(opts); err != nil {
		return err
	}
	return nil
}
