// Package secrets encrypts credentials before they are stored.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
)

// Box seals and opens values with AES-256-GCM under one instance key.
type Box struct {
	aead cipher.AEAD
}

// New builds a Box from a base64-encoded 32-byte key, as produced by
// `openssl rand -base64 32`.
func New(encodedKey string) (*Box, error) {
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil {
		return nil, fmt.Errorf("encryption key is not valid base64: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("encryption key must be 32 bytes, got %d", len(key))
	}
	return newBox(key)
}

// NewInsecureDev builds a Box from a fixed, public key. Anything sealed with
// it is effectively stored in the clear; it exists so development needs no
// setup. Its seed keeps the project's old name, so development databases
// sealed before the rename still open.
func NewInsecureDev() *Box {
	key := sha256.Sum256([]byte("reagent development key - not secret"))
	b, err := newBox(key[:])
	if err != nil {
		panic(err)
	}
	return b
}

func newBox(key []byte) (*Box, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plaintext. The label binds the ciphertext to its purpose, so
// a value copied into a different column or row fails to open.
func (b *Box) Seal(plaintext []byte, label string) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return b.aead.Seal(nonce, nonce, plaintext, []byte(label))
}

// Open decrypts a value produced by Seal with the same label.
func (b *Box) Open(sealed []byte, label string) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, errors.New("sealed value is too short")
	}
	plaintext, err := b.aead.Open(nil, sealed[:n], sealed[n:], []byte(label))
	if err != nil {
		return nil, errors.New("could not decrypt: wrong encryption key or corrupted value")
	}
	return plaintext, nil
}
