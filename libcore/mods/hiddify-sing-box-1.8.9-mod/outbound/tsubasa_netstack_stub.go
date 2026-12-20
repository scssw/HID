//go:build !with_gvisor

package outbound

import (
	"net/netip"
)

func newTsubasaOriginator(_ uint32, _, _ netip.Addr, _ func([]byte) error) (tsubasaOriginator, error) {
	return nil, nil
}
