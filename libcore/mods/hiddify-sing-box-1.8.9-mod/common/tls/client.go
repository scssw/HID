package tls

import (
	"context"
	"errors"
	"net"
	"os"
	"sync/atomic"

	"github.com/sagernet/sing-box/adapter"
	"github.com/sagernet/sing-box/common/badtls"
	C "github.com/sagernet/sing-box/constant"
	"github.com/sagernet/sing-box/option"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	aTLS "github.com/sagernet/sing/common/tls"
)

var ErrRealityVerificationFailed = E.New("reality verification failed")

type realityAdaptiveConfig interface {
	clientHandshakeWithMLKEM(ctx context.Context, conn net.Conn, useMLKEM bool) (aTLS.Conn, error)
	preferNoMLKEMState() *atomic.Bool
	isRealityVerificationFailed(err error) bool
}

func NewDialerFromOptions(ctx context.Context, router adapter.Router, dialer N.Dialer, serverAddress string, options option.OutboundTLSOptions) (N.Dialer, error) {
	if !options.Enabled {
		return dialer, nil
	}
	config, err := NewClient(ctx, serverAddress, options)
	if err != nil {
		return nil, err
	}
	return NewDialer(dialer, config), nil
}

func NewClient(ctx context.Context, serverAddress string, options option.OutboundTLSOptions) (Config, error) {
	if !options.Enabled {
		return nil, nil
	}
	if options.ECH != nil && options.ECH.Enabled {
		return NewECHClient(ctx, serverAddress, options)
	} else if options.Reality != nil && options.Reality.Enabled {
		return NewRealityClient(ctx, serverAddress, options)
	} else if options.UTLS != nil && options.UTLS.Enabled {
		return NewUTLSClient(ctx, serverAddress, options)
	} else {
		return NewSTDClient(ctx, serverAddress, options)
	}
}

func finishClientHandshake(ctx context.Context, conn net.Conn, handshakeFn func(context.Context) (aTLS.Conn, error)) (Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, C.TCPTimeout)
	defer cancel()
	tlsConn, err := handshakeFn(ctx)
	if err != nil {
		return nil, err
	}
	readWaitConn, err := badtls.NewReadWaitConn(tlsConn)
	if err == nil {
		return readWaitConn, nil
	} else if err != os.ErrInvalid {
		tlsConn.Close()
		return nil, err
	}
	return tlsConn, nil
}

func ClientHandshake(ctx context.Context, conn net.Conn, config Config) (Conn, error) {
	return finishClientHandshake(ctx, conn, func(ctx context.Context) (aTLS.Conn, error) {
		return aTLS.ClientHandshake(ctx, conn, config)
	})
}

// DialHandshake dials a TCP connection and performs the TLS handshake.
// For Reality clients, it automatically retries once with the opposite
// X25519MLKEM768 setting if verification fails and caches the working mode
// so both new and legacy Reality servers work transparently.
func DialHandshake(ctx context.Context, dialer N.Dialer, serverAddr M.Socksaddr, config Config) (Conn, error) {
	conn, err := dialer.DialContext(ctx, N.NetworkTCP, serverAddr)
	if err != nil {
		return nil, err
	}
	rc, isReality := config.(realityAdaptiveConfig)
	if !isReality {
		tlsConn, err := ClientHandshake(ctx, conn, config)
		if err != nil {
			conn.Close()
			return nil, err
		}
		return tlsConn, nil
	}

	preferNoMLKEM := rc.preferNoMLKEMState()
	useMLKEM := true
	if preferNoMLKEM != nil {
		useMLKEM = !preferNoMLKEM.Load()
	}
	tlsConn, err := finishClientHandshake(ctx, conn, func(ctx context.Context) (aTLS.Conn, error) {
		return rc.clientHandshakeWithMLKEM(ctx, conn, useMLKEM)
	})
	if err == nil {
		return tlsConn, nil
	}
	if !rc.isRealityVerificationFailed(err) {
		conn.Close()
		return nil, err
	}
	if !errors.Is(err, ErrRealityVerificationFailed) {
		conn.Close()
	}

	retryConn, dialErr := dialer.DialContext(ctx, N.NetworkTCP, serverAddr)
	if dialErr != nil {
		return nil, err
	}
	tlsConn, retryErr := finishClientHandshake(ctx, retryConn, func(ctx context.Context) (aTLS.Conn, error) {
		return rc.clientHandshakeWithMLKEM(ctx, retryConn, !useMLKEM)
	})
	if retryErr == nil {
		if preferNoMLKEM != nil {
			preferNoMLKEM.Store(useMLKEM)
		}
		return tlsConn, nil
	}
	if !errors.Is(retryErr, ErrRealityVerificationFailed) {
		retryConn.Close()
	}
	return nil, retryErr
}

type Dialer struct {
	dialer N.Dialer
	config Config
}

func NewDialer(dialer N.Dialer, config Config) N.Dialer {
	return &Dialer{dialer, config}
}

func (d *Dialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	if network != N.NetworkTCP {
		return nil, os.ErrInvalid
	}
	return DialHandshake(ctx, d.dialer, destination, d.config)
}

func (d *Dialer) ListenPacket(ctx context.Context, destination M.Socksaddr) (net.PacketConn, error) {
	return nil, os.ErrInvalid
}
