// Package secrets seals the small secrets Trelis stores at rest (an MCP
// server's static header, its OAuth client secret and its OAuth tokens) with
// AES-256-GCM. A ciphertext is bound to the row and field it was written for,
// so copying it to another row or column fails to open (ADR-0013).
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
)

// ErrNoSecretKey means no key is configured: every operation that needs one
// fails, so a feature that stores a secret fails closed.
var ErrNoSecretKey = errors.New("secret storage is not configured")

// KeySize is the AES-256 key length Seal and Open require.
const KeySize = 32

// nonceSize is GCM's standard nonce length, prepended to every ciphertext.
const nonceSize = 12

// Box seals and opens secrets with one AES-256-GCM key.
type Box struct {
	aead cipher.AEAD
}

// New returns a Box for key. A nil or empty key returns a nil Box and no
// error, which leaves secret storage unconfigured; any other key must be
// exactly KeySize bytes. The key itself never appears in an error.
func New(key []byte) (*Box, error) {
	if len(key) == 0 {
		return nil, nil
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("the secret key must be exactly %d bytes, got %d", KeySize, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret key: %w", err)
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plaintext with a random nonce and binds the ciphertext to aad,
// which names the row and field it belongs to. The nonce is prepended to the
// returned ciphertext.
func (b *Box) Seal(plaintext []byte, aad string) ([]byte, error) {
	if b == nil {
		return nil, ErrNoSecretKey
	}
	nonce := make([]byte, nonceSize)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("seal secret: %w", err)
	}
	sealed := b.aead.Seal(nonce, nonce, plaintext, []byte(aad))
	return sealed, nil
}

// Open decrypts a ciphertext Seal produced for the same aad. A ciphertext
// copied from another row or column, or tampered with, fails to open.
func (b *Box) Open(ciphertext []byte, aad string) ([]byte, error) {
	if b == nil {
		return nil, ErrNoSecretKey
	}
	if len(ciphertext) < nonceSize {
		return nil, errors.New("open secret: ciphertext is too short")
	}
	nonce, sealed := ciphertext[:nonceSize], ciphertext[nonceSize:]
	plaintext, err := b.aead.Open(nil, nonce, sealed, []byte(aad))
	if err != nil {
		return nil, errors.New("open secret: ciphertext cannot be read with this key")
	}
	return plaintext, nil
}
