// Copyright 2026 Sneat.app

package secret4sso

import (
	"encoding/base64"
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
	tampered := ciphertext[:len(ciphertext)-1] + "A"
	if _, err = cipher.Decrypt("space-1", tampered); err == nil {
		t.Fatal("tampered ciphertext was accepted")
	}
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
