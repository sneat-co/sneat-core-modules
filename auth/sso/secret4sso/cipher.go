// Copyright 2026 Sneat.app

package secret4sso

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"
)

const ciphertextPrefix = "v1:"

const keyPurpose = "sneat-sso-client-secret/aes-256-gcm/v1"

type Cipher interface {
	Encrypt(spaceID, plaintext string) (string, error)
	Decrypt(spaceID, ciphertext string) (string, error)
}

type AESGCM struct {
	aead cipher.AEAD
	rand io.Reader
}

var (
	aesNewCipher = aes.NewCipher
	cipherNewGCM = cipher.NewGCM
	hkdfKey      = hkdf.Key[hash.Hash]
)

func NewAESGCM(key []byte) (*AESGCM, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("SSO encryption key must be exactly 32 bytes, got %d", len(key))
	}
	block, err := aesNewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}
	aead, err := cipherNewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create AES-GCM: %w", err)
	}
	return &AESGCM{aead: aead, rand: rand.Reader}, nil
}

func NewAESGCMFromBase64(value string) (*AESGCM, error) {
	if strings.TrimSpace(value) == "" {
		return nil, errors.New("SNEAT_SSO_SECRET_KEY is required")
	}
	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("decode SNEAT_SSO_SECRET_KEY: %w", err)
	}
	return NewAESGCM(key)
}

// NewAESGCMFromPlatformRoot purpose-separates the SSO encryption key from a
// shared platform root. Callers can therefore use the existing secret-manager
// provisioned root without reusing its raw key bytes directly.
func NewAESGCMFromPlatformRoot(root []byte) (*AESGCM, error) {
	if len(root) < 32 {
		return nil, fmt.Errorf("platform crypto root must be at least 32 bytes, got %d", len(root))
	}
	key, err := hkdfKey(sha256.New, root, nil, keyPurpose, 32)
	if err != nil {
		return nil, fmt.Errorf("derive SSO encryption key: %w", err)
	}
	return NewAESGCM(key)
}

func NewAESGCMFromBase64PlatformRoot(value string) (*AESGCM, error) {
	if strings.TrimSpace(value) == "" {
		return nil, errors.New("platform crypto root is required")
	}
	root, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("decode platform crypto root: %w", err)
	}
	return NewAESGCMFromPlatformRoot(root)
}

func (c *AESGCM) Encrypt(spaceID, plaintext string) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("SSO cipher is not configured")
	}
	if spaceID == "" || plaintext == "" {
		return "", errors.New("space ID and client secret are required")
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(c.rand, nonce); err != nil {
		return "", fmt.Errorf("generate AES-GCM nonce: %w", err)
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), associatedData(spaceID))
	return ciphertextPrefix + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (c *AESGCM) Decrypt(spaceID, ciphertext string) (string, error) {
	if c == nil || c.aead == nil {
		return "", errors.New("SSO cipher is not configured")
	}
	if spaceID == "" || !strings.HasPrefix(ciphertext, ciphertextPrefix) {
		return "", errors.New("invalid encrypted SSO client secret")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ciphertext, ciphertextPrefix))
	if err != nil || len(sealed) < c.aead.NonceSize() {
		return "", errors.New("invalid encrypted SSO client secret")
	}
	nonce := sealed[:c.aead.NonceSize()]
	plaintext, err := c.aead.Open(nil, nonce, sealed[c.aead.NonceSize():], associatedData(spaceID))
	if err != nil {
		return "", errors.New("encrypted SSO client secret failed authentication")
	}
	return string(plaintext), nil
}

func associatedData(spaceID string) []byte {
	return []byte("sneat-sso-client-secret\x00" + spaceID)
}
