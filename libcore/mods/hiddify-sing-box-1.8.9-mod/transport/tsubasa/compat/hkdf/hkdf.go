package hkdf

import (
	"hash"
	"io"

	xhkdf "golang.org/x/crypto/hkdf"
)

// Extract mirrors Go 1.24's crypto/hkdf.Extract using golang.org/x/crypto/hkdf.
func Extract[H hash.Hash](h func() H, secret, salt []byte) ([]byte, error) {
	return xhkdf.Extract(func() hash.Hash { return h() }, secret, salt), nil
}

// Expand mirrors Go 1.24's crypto/hkdf.Expand using golang.org/x/crypto/hkdf.
func Expand[H hash.Hash](h func() H, pseudorandomKey []byte, info string, keyLength int) ([]byte, error) {
	r := xhkdf.Expand(func() hash.Hash { return h() }, pseudorandomKey, []byte(info))
	out := make([]byte, keyLength)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}
