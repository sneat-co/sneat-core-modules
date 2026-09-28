package testsaml

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"testing"

	"github.com/crewjam/saml/samlidp"
	"github.com/crewjam/saml/samlsp"
)

func validSPMetadata(t *testing.T) []byte {
	t.Helper()
	_, _, key, cert, err := SigningMaterial("Test SP")
	if err != nil {
		t.Fatalf("SigningMaterial: %v", err)
	}
	u, _ := url.Parse("http://example.com/saml")
	sp, err := samlsp.New(samlsp.Options{
		EntityID:    "http://example.com/saml/metadata",
		URL:         *u,
		Key:         key,
		Certificate: cert,
	})
	if err != nil {
		t.Fatalf("samlsp.New: %v", err)
	}
	data, err := xml.Marshal(sp.ServiceProvider.Metadata())
	if err != nil {
		t.Fatalf("xml.Marshal: %v", err)
	}
	return data
}

func TestSigningMaterial(t *testing.T) {
	// Happy path
	privPEM, certPEM, priv, cert, err := SigningMaterial("Test Happy")
	if err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if len(privPEM) == 0 || len(certPEM) == 0 || priv == nil || cert == nil {
		t.Fatal("expected non-empty keys and certificates")
	}

	// rsaGenerateKey error
	{
		orig := rsaGenerateKey
		rsaGenerateKey = func(random io.Reader, bits int) (*rsa.PrivateKey, error) {
			return nil, errors.New("simulated rsa error")
		}
		_, _, _, _, err := SigningMaterial("Test Err")
		rsaGenerateKey = orig
		if err == nil {
			t.Fatal("expected error on rsaGenerateKey failure")
		}
	}

	// x509CreateCertificate error
	{
		orig := x509CreateCertificate
		x509CreateCertificate = func(rand io.Reader, template, parent *x509.Certificate, pub, priv any) ([]byte, error) {
			return nil, errors.New("simulated create cert error")
		}
		_, _, _, _, err := SigningMaterial("Test Err")
		x509CreateCertificate = orig
		if err == nil {
			t.Fatal("expected error on x509CreateCertificate failure")
		}
	}

	// x509ParseCertificate error
	{
		orig := x509ParseCertificate
		x509ParseCertificate = func(der []byte) (*x509.Certificate, error) {
			return nil, errors.New("simulated parse cert error")
		}
		_, _, _, _, err := SigningMaterial("Test Err")
		x509ParseCertificate = orig
		if err == nil {
			t.Fatal("expected error on x509ParseCertificate failure")
		}
	}
}

func TestNewIDP(t *testing.T) {
	spMeta := validSPMetadata(t)

	// Happy path
	handler, idpMeta, err := NewIDP("http://127.0.0.1:8090/saml-idp", spMeta)
	if err != nil {
		t.Fatalf("expected nil error, got: %v", err)
	}
	if handler == nil || len(idpMeta) == 0 {
		t.Fatal("expected non-nil handler and non-empty metadata")
	}

	// Bad baseURL
	if _, _, err := NewIDP("://bad-url", spMeta); err == nil {
		t.Fatal("expected error on bad baseURL")
	}

	// Signing material error
	{
		orig := signingMaterialSeam
		signingMaterialSeam = func(cn string) ([]byte, []byte, *rsa.PrivateKey, *x509.Certificate, error) {
			return nil, nil, nil, nil, errors.New("simulated signing error")
		}
		_, _, err := NewIDP("http://127.0.0.1:8090/saml-idp", spMeta)
		signingMaterialSeam = orig
		if err == nil {
			t.Fatal("expected error on signingMaterialSeam failure")
		}
	}

	// Bad SP metadata XML
	if _, _, err := NewIDP("http://127.0.0.1:8090/saml-idp", []byte("invalid xml")); err == nil {
		t.Fatal("expected error on invalid SP metadata XML")
	}

	// storePut 1st call error
	{
		orig := storePut
		storePut = func(s *samlidp.MemoryStore, key string, val any) error {
			if key == "/services/datatug" {
				return errors.New("simulated datatug store error")
			}
			return orig(s, key, val)
		}
		_, _, err := NewIDP("http://127.0.0.1:8090/saml-idp", spMeta)
		storePut = orig
		if err == nil {
			t.Fatal("expected error on 1st storePut failure")
		}
	}

	// bcrypt error
	{
		orig := bcryptGenerateFromPwd
		bcryptGenerateFromPwd = func(pwd []byte, cost int) ([]byte, error) {
			return nil, errors.New("simulated bcrypt error")
		}
		_, _, err := NewIDP("http://127.0.0.1:8090/saml-idp", spMeta)
		bcryptGenerateFromPwd = orig
		if err == nil {
			t.Fatal("expected error on bcrypt error")
		}
	}

	// storePut 2nd call error
	{
		orig := storePut
		storePut = func(s *samlidp.MemoryStore, key string, val any) error {
			if key == "/users/"+AliceUsername {
				return errors.New("simulated user store error")
			}
			return orig(s, key, val)
		}
		_, _, err := NewIDP("http://127.0.0.1:8090/saml-idp", spMeta)
		storePut = orig
		if err == nil {
			t.Fatal("expected error on 2nd storePut failure")
		}
	}

	// samlidpNew error
	{
		orig := samlidpNew
		samlidpNew = func(opts samlidp.Options) (*samlidp.Server, error) {
			return nil, errors.New("simulated samlidp.New error")
		}
		_, _, err := NewIDP("http://127.0.0.1:8090/saml-idp", spMeta)
		samlidpNew = orig
		if err == nil {
			t.Fatal("expected error on samlidpNew failure")
		}
	}

	// xmlMarshalIndent error
	{
		orig := xmlMarshalIndent
		xmlMarshalIndent = func(v any, prefix, indent string) ([]byte, error) {
			return nil, errors.New("simulated xml marshal error")
		}
		_, _, err := NewIDP("http://127.0.0.1:8090/saml-idp", spMeta)
		xmlMarshalIndent = orig
		if err == nil {
			t.Fatal("expected error on xmlMarshalIndent failure")
		}
	}
}
