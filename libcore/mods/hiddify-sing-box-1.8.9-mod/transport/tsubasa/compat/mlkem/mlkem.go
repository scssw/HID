package mlkem

import (
	"crypto/rand"
	"errors"

	"github.com/cloudflare/circl/kem/mlkem/mlkem768"
)

const (
	EncapsulationKeySize768 = mlkem768.PublicKeySize
	CiphertextSize768       = mlkem768.CiphertextSize
	SharedKeySize           = mlkem768.SharedKeySize
)

// DecapsulationKey768 mirrors Go 1.24's crypto/mlkem.DecapsulationKey768.
type DecapsulationKey768 struct {
	pk *mlkem768.PublicKey
	sk *mlkem768.PrivateKey
}

// EncapsulationKey768 mirrors Go 1.24's crypto/mlkem.EncapsulationKey768.
type EncapsulationKey768 struct {
	pk *mlkem768.PublicKey
}

// GenerateKey768 generates a fresh ML-KEM-768 decapsulation key (FIPS 203).
func GenerateKey768() (*DecapsulationKey768, error) {
	pk, sk, err := mlkem768.GenerateKeyPair(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &DecapsulationKey768{pk: pk, sk: sk}, nil
}

// EncapsulationKey returns the corresponding public encapsulation key.
func (dk *DecapsulationKey768) EncapsulationKey() *EncapsulationKey768 {
	return &EncapsulationKey768{pk: dk.pk}
}

// Decapsulate recovers the 32-byte shared secret from ciphertext.
func (dk *DecapsulationKey768) Decapsulate(ciphertext []byte) ([]byte, error) {
	if len(ciphertext) != CiphertextSize768 {
		return nil, errors.New("mlkem: invalid ciphertext length")
	}
	ss := make([]byte, SharedKeySize)
	dk.sk.DecapsulateTo(ss, ciphertext)
	return ss, nil
}

// NewEncapsulationKey768 parses and validates a 1184-byte ML-KEM-768 encapsulation key.
func NewEncapsulationKey768(encapsulationKey []byte) (*EncapsulationKey768, error) {
	if len(encapsulationKey) != EncapsulationKeySize768 {
		return nil, errors.New("mlkem: invalid encapsulation key length")
	}
	pk := new(mlkem768.PublicKey)
	if err := pk.Unpack(encapsulationKey); err != nil {
		return nil, err
	}
	return &EncapsulationKey768{pk: pk}, nil
}

// Bytes encodes the encapsulation key as 1184 bytes.
func (ek *EncapsulationKey768) Bytes() []byte {
	out := make([]byte, EncapsulationKeySize768)
	ek.pk.Pack(out)
	return out
}

// Encapsulate generates a shared secret and ciphertext for ek.
// Return order matches Go 1.24 crypto/mlkem: (sharedKey, ciphertext).
func (ek *EncapsulationKey768) Encapsulate() (sharedKey, ciphertext []byte) {
	ciphertext = make([]byte, CiphertextSize768)
	sharedKey = make([]byte, SharedKeySize)
	ek.pk.EncapsulateTo(ciphertext, sharedKey, nil)
	return sharedKey, ciphertext
}
