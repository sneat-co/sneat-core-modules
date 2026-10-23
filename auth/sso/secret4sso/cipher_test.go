// Copyright 2026 Sneat.app

package secret4sso

import (
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"hash"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestAESGCMProtectsClientSecret(t *testing.T) {
	cipher, err := NewAESGCM(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := cipher.Encrypt("space-1", "client-secret")
	if err != nil {
		t.Fatal(err)
	}
	if ciphertext == "client-secret" {
		t.Fatal("client secret was stored in plaintext")
	}
	plaintext, err := cipher.Decrypt("space-1", ciphertext)
	if err != nil || plaintext != "client-secret" {
		t.Fatalf("unexpected decrypt result %q, %v", plaintext, err)
	}
	if _, err = cipher.Decrypt("space-2", ciphertext); err == nil {
		t.Fatal("ciphertext was not bound to the owning space")
	}
	tampered := flipCiphertextBit(t, ciphertext, -1, 0)
	if _, err = cipher.Decrypt("space-1", tampered); err == nil {
		t.Fatal("tampered ciphertext was accepted")
	}
}

// TestAESGCMRejectsEveryBitFlip proves tampering can't pass vacuously: for many
// seeded nonces, flipping any single bit of the sealed bytes must fail
// authentication. Replacing a base64 character is not enough, because the
// replacement may equal the original or differ only in the final character's
// non-significant padding bits, leaving the decoded bytes unchanged.
func TestAESGCMRejectsEveryBitFlip(t *testing.T) {
	cipher, err := NewAESGCM(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	for seed := uint64(0); seed < 64; seed++ {
		cipher.rand = rand.NewChaCha8([32]byte{byte(seed), byte(seed >> 8)})
		ciphertext, err := cipher.Encrypt("space-1", "client-secret")
		if err != nil {
			t.Fatal(err)
		}
		sealedLen := len(decodeSealed(t, ciphertext))
		for i := 0; i < sealedLen; i++ {
			for bit := 0; bit < 8; bit++ {
				tampered := flipCiphertextBit(t, ciphertext, i, bit)
				if _, err = cipher.Decrypt("space-1", tampered); err == nil {
					t.Fatalf("seed %d: ciphertext with byte %d bit %d flipped was accepted", seed, i, bit)
				}
			}
		}
	}
}

func decodeSealed(t *testing.T, ciphertext string) []byte {
	t.Helper()
	sealed, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ciphertext, ciphertextPrefix))
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

// flipCiphertextBit returns ciphertext with one bit of its decoded sealed bytes
// flipped; a negative index counts from the end.
func flipCiphertextBit(t *testing.T, ciphertext string, index, bit int) string {
	t.Helper()
	sealed := decodeSealed(t, ciphertext)
	if index < 0 {
		index += len(sealed)
	}
	sealed[index] ^= 1 << bit
	tampered := ciphertextPrefix + base64.RawURLEncoding.EncodeToString(sealed)
	if tampered == ciphertext {
		t.Fatal("tampering left the ciphertext unchanged")
	}
	return tampered
}

func TestPlatformRootUsesPurposeDerivedKey(t *testing.T) {
	cipher, err := NewAESGCMFromPlatformRoot(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = cipher.Encrypt("space-1", "client-secret"); err != nil {
		t.Fatal(err)
	}
	if _, err = NewAESGCMFromPlatformRoot(make([]byte, 31)); err == nil {
		t.Fatal("short platform root was accepted")
	}
	encoded := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if _, err = NewAESGCMFromBase64PlatformRoot(encoded); err != nil {
		t.Fatal(err)
	}
}

type errReader struct{}

func (errReader) Read(p []byte) (n int, err error) {
	return 0, errors.New("read error")
}

func TestNewAESGCM_Errors(t *testing.T) {
	if _, err := NewAESGCM([]byte("short")); err == nil {
		t.Fatal("expected error for short key")
	}

	origAes := aesNewCipher
	defer func() { aesNewCipher = origAes }()
	aesNewCipher = func(key []byte) (cipher.Block, error) {
		return nil, errors.New("aes error")
	}
	if _, err := NewAESGCM(make([]byte, 32)); err == nil {
		t.Fatal("expected error from aesNewCipher")
	}

	origGcm := cipherNewGCM
	defer func() { cipherNewGCM = origGcm }()
	aesNewCipher = origAes
	cipherNewGCM = func(b cipher.Block) (cipher.AEAD, error) {
		return nil, errors.New("gcm error")
	}
	if _, err := NewAESGCM(make([]byte, 32)); err == nil {
		t.Fatal("expected error from cipherNewGCM")
	}
}

func TestNewAESGCMFromBase64(t *testing.T) {
	if _, err := NewAESGCMFromBase64(""); err == nil {
		t.Fatal("expected error for empty string")
	}
	if _, err := NewAESGCMFromBase64("   "); err == nil {
		t.Fatal("expected error for whitespace string")
	}
	if _, err := NewAESGCMFromBase64("invalid!base64"); err == nil {
		t.Fatal("expected error for invalid base64")
	}
	valid := base64.StdEncoding.EncodeToString(make([]byte, 32))
	c, err := NewAESGCMFromBase64(valid)
	if err != nil || c == nil {
		t.Fatalf("unexpected error for valid base64: %v", err)
	}
}

func TestNewAESGCMFromPlatformRoot_HkdfError(t *testing.T) {
	origHkdf := hkdfKey
	defer func() { hkdfKey = origHkdf }()
	hkdfKey = func(hash func() hash.Hash, secret, salt []byte, info string, keyLen int) ([]byte, error) {
		return nil, errors.New("hkdf error")
	}
	if _, err := NewAESGCMFromPlatformRoot(make([]byte, 32)); err == nil {
		t.Fatal("expected hkdf error")
	}
}

func TestNewAESGCMFromBase64PlatformRoot_Errors(t *testing.T) {
	if _, err := NewAESGCMFromBase64PlatformRoot(""); err == nil {
		t.Fatal("expected error for empty string")
	}
	if _, err := NewAESGCMFromBase64PlatformRoot("   "); err == nil {
		t.Fatal("expected error for whitespace string")
	}
	if _, err := NewAESGCMFromBase64PlatformRoot("invalid!base64"); err == nil {
		t.Fatal("expected error for invalid base64")
	}
}

func TestAESGCM_Encrypt_Errors(t *testing.T) {
	var nilCipher *AESGCM
	if _, err := nilCipher.Encrypt("s1", "sec"); err == nil {
		t.Fatal("expected error on nil cipher")
	}
	emptyCipher := &AESGCM{}
	if _, err := emptyCipher.Encrypt("s1", "sec"); err == nil {
		t.Fatal("expected error on empty cipher")
	}

	c, err := NewAESGCM(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Encrypt("", "sec"); err == nil {
		t.Fatal("expected error on empty spaceID")
	}
	if _, err := c.Encrypt("s1", ""); err == nil {
		t.Fatal("expected error on empty plaintext")
	}

	c.rand = errReader{}
	if _, err := c.Encrypt("s1", "sec"); err == nil {
		t.Fatal("expected error on rand error")
	}
}

func TestAESGCM_Decrypt_Errors(t *testing.T) {
	var nilCipher *AESGCM
	if _, err := nilCipher.Decrypt("s1", "v1:abc"); err == nil {
		t.Fatal("expected error on nil cipher")
	}
	emptyCipher := &AESGCM{}
	if _, err := emptyCipher.Decrypt("s1", "v1:abc"); err == nil {
		t.Fatal("expected error on empty cipher")
	}

	c, err := NewAESGCM(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Decrypt("", "v1:abc"); err == nil {
		t.Fatal("expected error on empty spaceID")
	}
	if _, err := c.Decrypt("s1", "no-prefix"); err == nil {
		t.Fatal("expected error on invalid prefix")
	}
	if _, err := c.Decrypt("s1", "v1:???invalid-base64???"); err == nil {
		t.Fatal("expected error on invalid base64")
	}
	// valid base64 but shorter than NonceSize
	shortSealed := base64.RawURLEncoding.EncodeToString([]byte("short"))
	if _, err := c.Decrypt("s1", "v1:"+shortSealed); err == nil {
		t.Fatal("expected error on sealed payload shorter than nonce size")
	}
}
