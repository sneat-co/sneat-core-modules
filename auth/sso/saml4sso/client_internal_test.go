package saml4sso

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
)

func testCertMaterial(t *testing.T, keyBits int, notBefore, notAfter time.Time) (privPEM, certPEM []byte) {
	t.Helper()
	var privKey any
	var pubKey any
	var err error
	if keyBits > 0 {
		rsaKey, err := rsa.GenerateKey(rand.Reader, keyBits)
		if err != nil {
			t.Fatal(err)
		}
		privKey = rsaKey
		pubKey = &rsaKey.PublicKey
	} else {
		ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		privKey = ecKey
		pubKey = &ecKey.PublicKey
	}

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "Test SP"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pubKey, privKey)
	if err != nil {
		t.Fatal(err)
	}

	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if rsaKey, ok := privKey.(*rsa.PrivateKey); ok {
		privPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)})
	} else {
		ecDER, _ := x509.MarshalECPrivateKey(privKey.(*ecdsa.PrivateKey))
		privPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER})
	}
	return privPEM, certPEM
}

func TestNewFactory_Errors(t *testing.T) {
	now := time.Now()
	validPriv, validCert := testCertMaterial(t, 2048, now.Add(-time.Hour), now.Add(time.Hour))

	// Invalid PEM
	if _, err := NewFactory([]byte("bad"), []byte("bad"), "", "https://a.test/m", "https://a.test/a"); err == nil {
		t.Fatal("expected error on bad PEM")
	}

	// x509ParseCertificate error
	{
		orig := x509ParseCertificate
		x509ParseCertificate = func(der []byte) (*x509.Certificate, error) {
			return nil, errors.New("simulated cert parse error")
		}
		_, err := NewFactory(validPriv, validCert, "", "https://a.test/m", "https://a.test/a")
		x509ParseCertificate = orig
		if err == nil {
			t.Fatal("expected error on x509ParseCertificate failure")
		}
	}

	// Not a crypto.Signer
	{
		orig := tlsX509KeyPair
		tlsX509KeyPair = func(certPEMBlock, keyPEMBlock []byte) (tls.Certificate, error) {
			pair, _ := orig(certPEMBlock, keyPEMBlock)
			pair.PrivateKey = struct{}{} // not a crypto.Signer
			return pair, nil
		}
		_, err := NewFactory(validPriv, validCert, "", "https://a.test/m", "https://a.test/a")
		tlsX509KeyPair = orig
		if err == nil {
			t.Fatal("expected error when private key is not crypto.Signer")
		}
	}

	// ECDSA key (not RSA)
	{
		ecPriv, ecCert := testCertMaterial(t, 0, now.Add(-time.Hour), now.Add(time.Hour))
		if _, err := NewFactory(ecPriv, ecCert, "", "https://a.test/m", "https://a.test/a"); err == nil {
			t.Fatal("expected error when key is ECDSA")
		}
	}

	// RSA key < 2048 bits
	{
		rsa1024Priv, rsa1024Cert := testCertMaterial(t, 1024, now.Add(-time.Hour), now.Add(time.Hour))
		if _, err := NewFactory(rsa1024Priv, rsa1024Cert, "", "https://a.test/m", "https://a.test/a"); err == nil {
			t.Fatal("expected error when RSA key < 2048 bits")
		}
	}

	// Expired certificate
	{
		expPriv, expCert := testCertMaterial(t, 2048, now.Add(-2*time.Hour), now.Add(-time.Hour))
		if _, err := NewFactory(expPriv, expCert, "", "https://a.test/m", "https://a.test/a"); err == nil {
			t.Fatal("expected error when certificate is expired")
		}
	}

	// Invalid metadata URL
	if _, err := NewFactory(validPriv, validCert, "", "http://insecure.test/m", "https://a.test/a"); err == nil {
		t.Fatal("expected error on insecure metadata URL")
	}

	// Invalid acs URL
	if _, err := NewFactory(validPriv, validCert, "", "https://a.test/m", "http://insecure.test/a"); err == nil {
		t.Fatal("expected error on insecure acs URL")
	}

	// Default entityID from metadata URL
	f, err := NewFactory(validPriv, validCert, "   ", "https://a.test/m", "https://a.test/a")
	if err != nil {
		t.Fatal(err)
	}
	if f.entityID != "https://a.test/m" {
		t.Fatalf("expected default entityID, got %s", f.entityID)
	}
}

func TestNewLocalFactory_Errors(t *testing.T) {
	now := time.Now()
	validPriv, validCert := testCertMaterial(t, 2048, now.Add(-time.Hour), now.Add(time.Hour))

	// Bad PEM
	if _, err := NewLocalFactory([]byte("bad"), []byte("bad"), "", "http://127.0.0.1:8080/m", "http://127.0.0.1:8080/a"); err == nil {
		t.Fatal("expected error on bad PEM")
	}

	// Non-loopback metadata URL
	if _, err := NewLocalFactory(validPriv, validCert, "", "http://example.com/m", "http://127.0.0.1:8080/a"); err == nil {
		t.Fatal("expected error on non-loopback metadata URL")
	}

	// Non-loopback acs URL
	if _, err := NewLocalFactory(validPriv, validCert, "", "http://127.0.0.1:8080/m", "http://example.com/a"); err == nil {
		t.Fatal("expected error on non-loopback acs URL")
	}
}

func TestFactory_New_And_Metadata_Errors(t *testing.T) {
	now := time.Now()
	validPriv, validCert := testCertMaterial(t, 2048, now.Add(-time.Hour), now.Add(time.Hour))
	factory, err := NewLocalFactory(validPriv, validCert, "", "http://127.0.0.1:8080/m", "http://127.0.0.1:8080/a")
	if err != nil {
		t.Fatal(err)
	}

	// Nil factory New
	var nilF *Factory
	if _, err := nilF.New(ProviderConfig{}); err == nil {
		t.Fatal("expected error on nil factory New")
	}

	// Invalid IDP metadata XML in New
	if _, err := factory.New(ProviderConfig{IDPMetadataXML: "invalid xml"}); err == nil {
		t.Fatal("expected error on invalid IDPMetadataXML")
	}

	// Invalid IDP metadata in New (no signing cert)
	idpNoSigning := `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="http://idp.test">
		<IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
			<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="http://127.0.0.1:8080/sso"/>
		</IDPSSODescriptor>
	</EntityDescriptor>`
	if _, err := factory.New(ProviderConfig{IDPMetadataXML: idpNoSigning}); err == nil {
		t.Fatal("expected error on IDP metadata without signing certificate")
	}

	// Nil factory Metadata
	if _, err := nilF.Metadata(); err == nil {
		t.Fatal("expected error on nil factory Metadata")
	}

	// MarshalIndent error in Metadata
	{
		orig := xmlMarshalIndent
		xmlMarshalIndent = func(v any, prefix, indent string) ([]byte, error) {
			return nil, errors.New("simulated marshal error")
		}
		_, err := factory.Metadata()
		xmlMarshalIndent = orig
		if err == nil {
			t.Fatal("expected error on xmlMarshalIndent failure")
		}
	}
}

func TestClient_AuthorizationURL_Errors(t *testing.T) {
	c := &client{sp: &saml.ServiceProvider{IDPMetadata: &saml.EntityDescriptor{}}}

	// makeAuthenticationRequest error
	{
		orig := makeAuthenticationRequest
		makeAuthenticationRequest = func(sp *saml.ServiceProvider, bindingLocation, binding, responseBinding string) (*saml.AuthnRequest, error) {
			return nil, errors.New("simulated auth request error")
		}
		_, _, err := c.AuthorizationURL("state")
		makeAuthenticationRequest = orig
		if err == nil {
			t.Fatal("expected error on makeAuthenticationRequest failure")
		}
	}

	// redirectRequest error
	{
		orig := redirectRequest
		redirectRequest = func(req *saml.AuthnRequest, relayState string, sp *saml.ServiceProvider) (*url.URL, error) {
			return nil, errors.New("simulated redirect error")
		}
		_, _, err := c.AuthorizationURL("state")
		redirectRequest = orig
		if err == nil {
			t.Fatal("expected error on redirectRequest failure")
		}
	}
}

func TestClient_VerifyResponse_Branches(t *testing.T) {
	c := &client{sp: &saml.ServiceProvider{IDPMetadata: &saml.EntityDescriptor{EntityID: "idp"}}}

	// Method != POST
	getReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/acs", nil)
	if _, err := c.VerifyResponse(getReq, "req1"); err == nil {
		t.Fatal("expected error on GET method")
	}

	// ParseForm error
	badFormReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/acs", strings.NewReader("bad=%"))
	badFormReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := c.VerifyResponse(badFormReq, "req1"); err == nil {
		t.Fatal("expected error on bad form")
	}

	// Missing SAMLResponse
	emptyRespReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/acs", strings.NewReader("foo=bar"))
	emptyRespReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := c.VerifyResponse(emptyRespReq, "req1"); err == nil {
		t.Fatal("expected error on missing SAMLResponse")
	}

	// Invalid base64 encoding
	badB64Req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/acs", strings.NewReader("SAMLResponse=!!!not-base64"))
	badB64Req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := c.VerifyResponse(badB64Req, "req1"); err == nil {
		t.Fatal("expected error on bad base64")
	}

	// Contains SHA-1
	sha1Payload := base64.StdEncoding.EncodeToString([]byte("<Response><SignatureMethod Algorithm=\"http://www.w3.org/2000/09/xmldsig#rsa-sha1\"/></Response>"))
	sha1Req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/acs", strings.NewReader("SAMLResponse="+url.QueryEscape(sha1Payload)))
	sha1Req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := c.VerifyResponse(sha1Req, "req1"); err == nil {
		t.Fatal("expected error on SHA-1 signature")
	}

	// HTTP-POST-SimpleSign carries its SigAlg in a form field, outside the XML:
	// a SHA-1 SigAlg is refused before the library parses anything.
	{
		orig := parseResponse
		parseResponse = func(*saml.ServiceProvider, *http.Request, []string) (*saml.Assertion, error) {
			t.Fatal("a SHA-1 SimpleSign response must be refused before parsing")
			return nil, nil
		}
		clean := base64.StdEncoding.EncodeToString([]byte("<Response></Response>"))
		form := "SAMLResponse=" + url.QueryEscape(clean) + "&SigAlg=" + url.QueryEscape("http://www.w3.org/2000/09/xmldsig#rsa-sha1") + "&Signature=c2ln"
		simpleSign := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/acs", strings.NewReader(form))
		simpleSign.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		_, err := c.VerifyResponse(simpleSign, "req1")
		parseResponse = orig
		if err == nil || !strings.Contains(err.Error(), "SHA-1") {
			t.Fatalf("SHA-1 SimpleSign response: err=%v, want the SHA-1 refusal", err)
		}
	}

	validXMLPayload := base64.StdEncoding.EncodeToString([]byte("<Response></Response>"))
	postReq := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/acs", strings.NewReader("SAMLResponse="+url.QueryEscape(validXMLPayload)))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return r
	}

	// parseResponse error
	{
		orig := parseResponse
		parseResponse = func(sp *saml.ServiceProvider, req *http.Request, possibleRequestIDs []string) (*saml.Assertion, error) {
			return nil, errors.New("simulated parse response error")
		}
		_, err := c.VerifyResponse(postReq(), "req1")
		parseResponse = orig
		if err == nil {
			t.Fatal("expected error on parseResponse failure")
		}
	}

	// assertion.Subject == nil
	{
		orig := parseResponse
		parseResponse = func(sp *saml.ServiceProvider, req *http.Request, possibleRequestIDs []string) (*saml.Assertion, error) {
			return &saml.Assertion{}, nil
		}
		_, err := c.VerifyResponse(postReq(), "req1")
		parseResponse = orig
		if err == nil {
			t.Fatal("expected error on nil Subject")
		}
	}

	// transient NameID without subject attribute
	{
		orig := parseResponse
		parseResponse = func(sp *saml.ServiceProvider, req *http.Request, possibleRequestIDs []string) (*saml.Assertion, error) {
			return &saml.Assertion{
				Subject: &saml.Subject{
					NameID: &saml.NameID{
						Value:  "transient-val",
						Format: string(saml.TransientNameIDFormat),
					},
				},
			}, nil
		}
		_, err := c.VerifyResponse(postReq(), "req1")
		parseResponse = orig
		if err == nil {
			t.Fatal("expected error on transient NameID without subject attribute")
		}
	}

	// transient NameID with subject attribute and EmailAddressNameIDFormat
	{
		orig := parseResponse
		parseResponse = func(sp *saml.ServiceProvider, req *http.Request, possibleRequestIDs []string) (*saml.Assertion, error) {
			return &saml.Assertion{
				Subject: &saml.Subject{
					NameID: &saml.NameID{
						Value:  "bob@acme.test",
						Format: string(saml.EmailAddressNameIDFormat),
					},
				},
				AttributeStatements: []saml.AttributeStatement{
					{
						Attributes: []saml.Attribute{
							{
								Name:   "subject-id",
								Values: []saml.AttributeValue{{Value: "bob-uid"}},
							},
						},
					},
				},
			}, nil
		}
		ident, err := c.VerifyResponse(postReq(), "req1")
		parseResponse = orig
		if err != nil || ident.Email != "bob@acme.test" {
			t.Fatalf("unexpected result: %+v, %v", ident, err)
		}
	}

	// No email attribute
	{
		orig := parseResponse
		parseResponse = func(sp *saml.ServiceProvider, req *http.Request, possibleRequestIDs []string) (*saml.Assertion, error) {
			return &saml.Assertion{
				Subject: &saml.Subject{
					NameID: &saml.NameID{
						Value:  "user-1",
						Format: string(saml.PersistentNameIDFormat),
					},
				},
			}, nil
		}
		_, err := c.VerifyResponse(postReq(), "req1")
		parseResponse = orig
		if err == nil {
			t.Fatal("expected error on missing email")
		}
	}
}

func TestValidateIDPMetadata_Branches(t *testing.T) {
	// Expired metadata
	past := time.Now().Add(-time.Hour)
	expiredMeta := &saml.EntityDescriptor{
		EntityID:   "http://idp.test",
		ValidUntil: past,
		IDPSSODescriptors: []saml.IDPSSODescriptor{
			{
				SingleSignOnServices: []saml.Endpoint{
					{Binding: saml.HTTPRedirectBinding, Location: "http://127.0.0.1:8080/sso"},
				},
			},
		},
	}
	expiredXML, _ := xml.Marshal(expiredMeta)
	if _, err := parseMetadata(string(expiredXML)); err == nil {
		t.Fatal("expected error on expired metadata")
	}

	// validUntil in future
	future := time.Now().Add(time.Hour)
	validUntilMeta := &saml.EntityDescriptor{
		EntityID:   "http://idp.test",
		ValidUntil: future,
		IDPSSODescriptors: []saml.IDPSSODescriptor{
			{
				SingleSignOnServices: []saml.Endpoint{
					{Binding: saml.HTTPRedirectBinding, Location: "http://127.0.0.1:8080/sso"},
				},
			},
		},
	}
	validUntilXML, _ := xml.Marshal(validUntilMeta)
	parsed, err := parseMetadata(string(validUntilXML))
	if err != nil {
		t.Fatal(err)
	}
	if parsed == nil {
		t.Fatal("expected parsed metadata")
	}

	// ECDSA certificate in IDP metadata
	now := time.Now()
	_, ecCertPEM := testCertMaterial(t, 0, now.Add(-time.Hour), now.Add(time.Hour))
	block, _ := pem.Decode(ecCertPEM)
	ecCertB64 := base64.StdEncoding.EncodeToString(block.Bytes)

	ecdsaIDPMeta := fmt.Sprintf(`<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="http://idp.test">
		<IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
			<KeyDescriptor use="signing">
				<KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#">
					<X509Data>
						<X509Certificate>%s</X509Certificate>
					</X509Data>
				</KeyInfo>
			</KeyDescriptor>
			<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="http://127.0.0.1:8080/sso"/>
		</IDPSSODescriptor>
	</EntityDescriptor>`, ecCertB64)

	parsedECDSA, err := parseMetadata(ecdsaIDPMeta)
	if err != nil {
		t.Fatal(err)
	}
	if err = validateIDPMetadata(parsedECDSA, true); err != nil {
		t.Fatalf("expected valid ECDSA IDP metadata, got: %v", err)
	}

	// Malformed endpoints, skipped key descriptors (use="encryption", bad base64, expired cert)
	_, expCertPEM := testCertMaterial(t, 2048, now.Add(-2*time.Hour), now.Add(-time.Hour))
	expBlock, _ := pem.Decode(expCertPEM)
	expCertB64 := base64.StdEncoding.EncodeToString(expBlock.Bytes)

	multiBranchMeta := fmt.Sprintf(`<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="http://idp.test">
		<IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
			<KeyDescriptor use="encryption">
				<KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#">
					<X509Data><X509Certificate>%s</X509Certificate></X509Data>
				</KeyInfo>
			</KeyDescriptor>
			<KeyDescriptor use="signing">
				<KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#">
					<X509Data>
						<X509Certificate>not!base64</X509Certificate>
						<X509Certificate>%s</X509Certificate>
						<X509Certificate>%s</X509Certificate>
					</X509Data>
				</KeyInfo>
			</KeyDescriptor>
			<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST" Location="http://127.0.0.1:8080/sso"/>
			<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="http://user:pass@127.0.0.1:8080/sso"/>
			<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="http://127.0.0.1:8080/sso"/>
		</IDPSSODescriptor>
	</EntityDescriptor>`, ecCertB64, expCertB64, ecCertB64)

	parsedMulti, err := parseMetadata(multiBranchMeta)
	if err != nil {
		t.Fatal(err)
	}
	if err = validateIDPMetadata(parsedMulti, true); err != nil {
		t.Fatalf("expected valid multi-branch metadata, got: %v", err)
	}
}

func TestURLHelpers_And_FirstAttribute(t *testing.T) {
	// strictHTTPSURL
	if _, err := strictHTTPSURL("http://example.com"); err == nil {
		t.Fatal("expected error on http")
	}
	if _, err := strictHTTPSURL("https://user:pass@example.com"); err == nil {
		t.Fatal("expected error on userinfo")
	}
	if _, err := strictHTTPSURL("https://example.com?query=1"); err == nil {
		t.Fatal("expected error on query")
	}
	if _, err := strictHTTPSURL("https://example.com#fragment"); err == nil {
		t.Fatal("expected error on fragment")
	}

	// parseLoopbackURL
	if _, err := parseLoopbackURL("https://localhost"); err == nil {
		t.Fatal("expected error on https")
	}
	if _, err := parseLoopbackURL("http://8.8.8.8"); err == nil {
		t.Fatal("expected error on non-loopback")
	}

	// isLoopbackHost
	if !isLoopbackHost("localhost") || !isLoopbackHost("LocalHost") {
		t.Fatal("expected localhost to be loopback")
	}
	if !isLoopbackHost("127.0.0.1") || !isLoopbackHost("::1") {
		t.Fatal("expected 127.0.0.1 and ::1 to be loopback")
	}
	if isLoopbackHost("8.8.8.8") || isLoopbackHost("not-an-ip") {
		t.Fatal("expected 8.8.8.8 and not-an-ip to not be loopback")
	}

	// firstAttribute with no matches
	assertion := &saml.Assertion{
		AttributeStatements: []saml.AttributeStatement{
			{
				Attributes: []saml.Attribute{
					{Name: "other", Values: []saml.AttributeValue{{Value: "val"}}},
				},
			},
		},
	}
	if got := firstAttribute(assertion, []string{"unmatched"}); got != "" {
		t.Fatalf("expected empty string, got: %q", got)
	}
}

// The library itself refuses SHA-1 for every signature it verifies, including
// HTTP-POST-SimpleSign and HTTP-Redirect signatures the XML scan cannot see.
func TestFactory_ServiceProviderRejectsSHA1(t *testing.T) {
	sp := (&Factory{}).serviceProvider(&saml.EntityDescriptor{})
	if !sp.RejectSHA1Signatures {
		t.Fatal("ServiceProvider must set RejectSHA1Signatures")
	}
}
