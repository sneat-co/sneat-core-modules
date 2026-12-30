// Copyright 2026 Sneat.app

package saml4sso_test

import (
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/testsaml"
)

func TestMetadataAndSignedAuthenticationRequest(t *testing.T) {
	privateKey, certificate, _, _, err := testsaml.SigningMaterial("SSO test SP")
	if err != nil {
		t.Fatal(err)
	}
	factory, err := saml4sso.NewLocalFactory(
		privateKey, certificate,
		"http://127.0.0.1:8090/v0/sso/saml/metadata",
		"http://127.0.0.1:8090/v0/sso/saml/metadata",
		"http://127.0.0.1:8090/v0/sso/saml/acs",
	)
	if err != nil {
		t.Fatal(err)
	}
	spMetadata, err := factory.Metadata()
	if err != nil || !strings.Contains(string(spMetadata), "AuthnRequestsSigned=\"true\"") {
		t.Fatalf("invalid SP metadata: %v\n%s", err, spMetadata)
	}
	_, idpMetadata, err := testsaml.NewIDP("http://127.0.0.1:8090/saml-idp", spMetadata)
	if err != nil {
		t.Fatal(err)
	}
	entityID, err := factory.ValidateMetadata(string(idpMetadata))
	if err != nil || entityID != "http://127.0.0.1:8090/saml-idp/metadata" {
		t.Fatalf("valid IdP metadata rejected: entity=%q err=%v", entityID, err)
	}
	client, err := factory.New(saml4sso.ProviderConfig{IDPMetadataXML: string(idpMetadata)})
	if err != nil {
		t.Fatal(err)
	}
	authorizationURL, requestID, err := client.AuthorizationURL("signed-state")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(authorizationURL)
	if err != nil || requestID == "" || parsed.Query().Get("SAMLRequest") == "" || parsed.Query().Get("Signature") == "" {
		t.Fatalf("unsigned or malformed SAML request: %s, id=%q, err=%v", authorizationURL, requestID, err)
	}
	if parsed.Query().Get("RelayState") != "signed-state" || !strings.Contains(parsed.Query().Get("SigAlg"), "rsa-sha256") {
		t.Fatalf("SAML request lacks safe correlation/signature algorithm: %s", authorizationURL)
	}
	// RelayState is escaped exactly once: a state with reserved characters
	// comes back from the query unchanged.
	const reserved = "a=b+c/d:e%f"
	authorizationURL, _, err = client.AuthorizationURL(reserved)
	if err != nil {
		t.Fatal(err)
	}
	if parsed, err = url.Parse(authorizationURL); err != nil || parsed.Query().Get("RelayState") != reserved {
		t.Fatalf("RelayState = %q, want %q (escaped once): %s", parsed.Query().Get("RelayState"), reserved, authorizationURL)
	}
}

func TestRejectsUnsafeMetadata(t *testing.T) {
	privateKey, certificate, _, _, err := testsaml.SigningMaterial("SSO test SP")
	if err != nil {
		t.Fatal(err)
	}
	factory, err := saml4sso.NewLocalFactory(
		privateKey, certificate,
		"http://127.0.0.1:8090/v0/sso/saml/metadata",
		"http://127.0.0.1:8090/v0/sso/saml/metadata",
		"http://127.0.0.1:8090/v0/sso/saml/acs",
	)
	if err != nil {
		t.Fatal(err)
	}
	for name, metadata := range map[string]string{
		"doctype":    `<!DOCTYPE foo><EntityDescriptor entityID="https://evil.test"/>`,
		"not an IdP": `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://evil.test"/>`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := factory.ValidateMetadata(metadata); err == nil {
				t.Fatal("unsafe metadata was accepted")
			}
		})
	}
}

func TestProductionFactoryRejectsInsecureIDPEndpoint(t *testing.T) {
	privateKey, certificate, _, _, err := testsaml.SigningMaterial("SSO production-policy SP")
	if err != nil {
		t.Fatal(err)
	}
	factory, err := saml4sso.NewFactory(
		privateKey, certificate,
		"https://api.sneat.test/v0/sso/saml/metadata",
		"https://api.sneat.test/v0/sso/saml/metadata",
		"https://api.sneat.test/v0/sso/saml/acs",
	)
	if err != nil {
		t.Fatal(err)
	}
	spMetadata, err := factory.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	_, idpMetadata, err := testsaml.NewIDP("http://127.0.0.1:8090/saml-idp", spMetadata)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = factory.ValidateMetadata(string(idpMetadata)); err == nil {
		t.Fatal("production SAML accepted an insecure IdP endpoint")
	}
}

func TestSignedSAMLResponseRoundTrip(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()
	privateKey, certificate, _, _, err := testsaml.SigningMaterial("SSO round-trip SP")
	if err != nil {
		t.Fatal(err)
	}
	factory, err := saml4sso.NewLocalFactory(
		privateKey, certificate, server.URL+"/v0/sso/saml/metadata",
		server.URL+"/v0/sso/saml/metadata", server.URL+"/v0/sso/saml/acs",
	)
	if err != nil {
		t.Fatal(err)
	}
	spMetadata, err := factory.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	idp, idpMetadata, err := testsaml.NewIDP(server.URL+"/saml-idp", spMetadata)
	if err != nil {
		t.Fatal(err)
	}
	mux.Handle("/saml-idp/", http.StripPrefix("/saml-idp", idp))
	client, err := factory.New(saml4sso.ProviderConfig{IDPMetadataXML: string(idpMetadata)})
	if err != nil {
		t.Fatal(err)
	}
	authorizationURL, requestID, err := client.AuthorizationURL("round-trip-state")
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	httpClient := &http.Client{Jar: jar}
	response, err := httpClient.Get(authorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	loginFields := htmlFormFields(t, response.Body)
	_ = response.Body.Close()
	loginFields.Set("user", testsaml.AliceUsername)
	loginFields.Set("password", testsaml.AlicePassword)
	response, err = httpClient.PostForm(server.URL+"/saml-idp/sso", loginFields)
	if err != nil {
		t.Fatal(err)
	}
	assertionFields := htmlFormFields(t, response.Body)
	_ = response.Body.Close()
	acsRequest := httptest.NewRequest(http.MethodPost, server.URL+"/v0/sso/saml/acs", strings.NewReader(assertionFields.Encode()))
	// Match the loopback client address the IdP placed in SubjectConfirmationData.
	acsRequest.RemoteAddr = "127.0.0.1:1234"
	acsRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	identity, err := client.VerifyResponse(acsRequest, requestID)
	if err != nil {
		t.Fatal(err)
	}
	if identity.Email != testsaml.AliceEmail {
		t.Fatalf("unexpected SAML identity email: %+v", identity)
	}
	// crewjam/saml 0.6 issues the email-format NameID: the subject is the email.
	if identity.Subject != testsaml.AliceEmail {
		t.Fatalf("unexpected SAML identity subject: %+v", identity)
	}
}

func htmlFormFields(t *testing.T, reader io.Reader) url.Values {
	t.Helper()
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	values := url.Values{}
	for _, match := range regexp.MustCompile(`name="([^"]+)"[^>]*value="([^"]*)"`).FindAllStringSubmatch(string(body), -1) {
		values.Set(html.UnescapeString(match[1]), html.UnescapeString(match[2]))
	}
	return values
}
