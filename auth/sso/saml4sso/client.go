// Copyright 2026 Sneat.app

package saml4sso

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"
)

const maxSAMLDocumentSize = 1 << 20

type ProviderConfig struct {
	IDPMetadataXML string
}

type Identity struct {
	Issuer  string
	Subject string
	Email   string
	Name    string
}

type Client interface {
	AuthorizationURL(relayState string) (authorizationURL, requestID string, err error)
	VerifyResponse(request *http.Request, requestID string) (Identity, error)
}

type Factory struct {
	key         crypto.Signer
	certificate *x509.Certificate
	entityID    string
	metadataURL url.URL
	acsURL      url.URL
}

var (
	tlsX509KeyPair            = tls.X509KeyPair
	x509ParseCertificate      = x509.ParseCertificate
	xmlMarshalIndent          = xml.MarshalIndent
	makeAuthenticationRequest = func(sp *saml.ServiceProvider, bindingLocation string, binding string, responseBinding string) (*saml.AuthnRequest, error) {
		return sp.MakeAuthenticationRequest(bindingLocation, binding, responseBinding)
	}
	redirectRequest = func(req *saml.AuthnRequest, relayState string, sp *saml.ServiceProvider) (*url.URL, error) {
		return req.Redirect(relayState, sp)
	}
	parseResponse = func(sp *saml.ServiceProvider, req *http.Request, possibleRequestIDs []string) (*saml.Assertion, error) {
		return sp.ParseResponse(req, possibleRequestIDs)
	}
)

func NewFactory(privateKeyPEM, certificatePEM []byte, entityID, metadataURL, acsURL string) (*Factory, error) {
	keyPair, err := tlsX509KeyPair(certificatePEM, privateKeyPEM)
	if err != nil {
		return nil, fmt.Errorf("load SAML SP signing material: %w", err)
	}
	certificate, err := x509ParseCertificate(keyPair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse SAML SP certificate: %w", err)
	}
	key, ok := keyPair.PrivateKey.(crypto.Signer)
	if !ok {
		return nil, errors.New("SAML SP private key cannot sign")
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	if !ok || rsaKey.N.BitLen() < 2048 {
		return nil, errors.New("SAML SP signing key must be RSA with at least 2048 bits")
	}
	now := time.Now()
	if now.Before(certificate.NotBefore) || !now.Before(certificate.NotAfter) {
		return nil, errors.New("SAML SP certificate is not currently valid")
	}
	metadata, err := strictHTTPSURL(metadataURL)
	if err != nil {
		return nil, fmt.Errorf("invalid SAML metadata URL: %w", err)
	}
	acs, err := strictHTTPSURL(acsURL)
	if err != nil {
		return nil, fmt.Errorf("invalid SAML ACS URL: %w", err)
	}
	if strings.TrimSpace(entityID) == "" {
		entityID = metadata.String()
	}
	return &Factory{key: key, certificate: certificate, entityID: entityID, metadataURL: *metadata, acsURL: *acs}, nil
}

func NewLocalFactory(privateKeyPEM, certificatePEM []byte, entityID, metadataURL, acsURL string) (*Factory, error) {
	factory, err := NewFactory(privateKeyPEM, certificatePEM, entityID, strings.Replace(metadataURL, "http://", "https://", 1), strings.Replace(acsURL, "http://", "https://", 1))
	if err != nil {
		return nil, err
	}
	factory.metadataURL, err = parseLoopbackURL(metadataURL)
	if err != nil {
		return nil, err
	}
	factory.acsURL, err = parseLoopbackURL(acsURL)
	return factory, err
}

func (f *Factory) ValidateMetadata(metadataXML string) (string, error) {
	metadata, err := parseMetadata(metadataXML)
	if err != nil {
		return "", err
	}
	if err = validateIDPMetadata(metadata, f.acsURL.Scheme == "http"); err != nil {
		return "", err
	}
	return metadata.EntityID, nil
}

func (f *Factory) New(config ProviderConfig) (Client, error) {
	if f == nil || f.key == nil || f.certificate == nil {
		return nil, errors.New("SAML SP signing material is not configured")
	}
	metadata, err := parseMetadata(config.IDPMetadataXML)
	if err != nil {
		return nil, err
	}
	if err = validateIDPMetadata(metadata, f.acsURL.Scheme == "http"); err != nil {
		return nil, err
	}
	return &client{sp: f.serviceProvider(metadata)}, nil
}

func (f *Factory) serviceProvider(metadata *saml.EntityDescriptor) *saml.ServiceProvider {
	return &saml.ServiceProvider{
		EntityID: f.entityID, Key: f.key, Certificate: f.certificate,
		MetadataURL: f.metadataURL, AcsURL: f.acsURL, IDPMetadata: metadata,
		AuthnNameIDFormat: saml.PersistentNameIDFormat,
		SignatureMethod:   dsig.RSASHA256SignatureMethod,
		AllowIDPInitiated: false,
		// crewjam/saml 0.6 also accepts HTTP-POST-SimpleSign responses, whose
		// SigAlg travels in a form field the raw-XML scan in VerifyResponse
		// never sees; refuse SHA-1 in the library for every signature it checks.
		RejectSHA1Signatures: true,
	}
}

func (f *Factory) Metadata() ([]byte, error) {
	if f == nil || f.key == nil || f.certificate == nil {
		return nil, errors.New("SAML SP signing material is not configured")
	}
	sp := f.serviceProvider(&saml.EntityDescriptor{})
	data, err := xmlMarshalIndent(sp.Metadata(), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal SAML SP metadata: %w", err)
	}
	return append([]byte(xml.Header), data...), nil
}

type client struct{ sp *saml.ServiceProvider }

func (c *client) AuthorizationURL(relayState string) (string, string, error) {
	request, err := makeAuthenticationRequest(c.sp, c.sp.GetSSOBindingLocation(saml.HTTPRedirectBinding), saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	// crewjam/saml 0.6 query-escapes RelayState itself; escaping it here too
	// would hand the IdP a double-escaped value that no longer matches the
	// stored state on the ACS round trip.
	redirect, err := redirectRequest(request, relayState, c.sp)
	if err != nil {
		return "", "", err
	}
	return redirect.String(), request.ID, nil
}

func (c *client) VerifyResponse(request *http.Request, requestID string) (Identity, error) {
	if request.Method != http.MethodPost {
		return Identity{}, errors.New("SAML ACS requires POST")
	}
	if err := request.ParseForm(); err != nil {
		return Identity{}, errors.New("invalid SAML form response")
	}
	encoded := request.PostForm.Get("SAMLResponse")
	if encoded == "" || len(encoded) > base64.StdEncoding.EncodedLen(maxSAMLDocumentSize) {
		return Identity{}, errors.New("invalid SAML response size")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) > maxSAMLDocumentSize {
		return Identity{}, errors.New("invalid SAML response encoding")
	}
	lower := strings.ToLower(string(raw))
	if strings.Contains(lower, "rsa-sha1") || strings.Contains(lower, "dsa-sha1") || strings.Contains(lower, "xmlenc#sha1") {
		return Identity{}, errors.New("SAML SHA-1 signatures are not accepted")
	}
	if strings.Contains(strings.ToLower(request.PostForm.Get("SigAlg")), "sha1") {
		return Identity{}, errors.New("SAML SHA-1 signatures are not accepted")
	}
	assertion, err := parseResponse(c.sp, request, []string{requestID})
	if err != nil {
		return Identity{}, fmt.Errorf("SAML assertion validation failed: %w", err)
	}
	if assertion.Subject == nil || assertion.Subject.NameID == nil || strings.TrimSpace(assertion.Subject.NameID.Value) == "" {
		return Identity{}, errors.New("SAML assertion has no stable NameID")
	}
	subject := strings.TrimSpace(assertion.Subject.NameID.Value)
	if assertion.Subject.NameID.Format == string(saml.TransientNameIDFormat) {
		subject = firstAttribute(assertion, []string{
			"urn:oasis:names:tc:SAML:attribute:subject-id", "subject-id",
			"urn:oid:0.9.2342.19200300.100.1.1", "uid",
		})
		if subject == "" {
			return Identity{}, errors.New("transient SAML NameID requires an immutable subject attribute")
		}
	}
	email := firstAttribute(assertion, []string{
		"email", "mail", "emailAddress",
		"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress",
		"urn:oid:0.9.2342.19200300.100.1.3",
	})
	if email == "" && assertion.Subject.NameID.Format == string(saml.EmailAddressNameIDFormat) {
		email = assertion.Subject.NameID.Value
	}
	if email == "" {
		return Identity{}, errors.New("SAML assertion has no email attribute")
	}
	name := firstAttribute(assertion, []string{
		"displayName", "commonName", "cn", "name",
		"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/name",
	})
	return Identity{
		Issuer: c.sp.IDPMetadata.EntityID, Subject: subject,
		Email: strings.ToLower(strings.TrimSpace(email)), Name: strings.TrimSpace(name),
	}, nil
}

func firstAttribute(assertion *saml.Assertion, names []string) string {
	for _, statement := range assertion.AttributeStatements {
		for _, attribute := range statement.Attributes {
			for _, name := range names {
				if strings.EqualFold(attribute.Name, name) || strings.EqualFold(attribute.FriendlyName, name) {
					for _, value := range attribute.Values {
						if result := strings.TrimSpace(value.Value); result != "" {
							return result
						}
					}
				}
			}
		}
	}
	return ""
}

func parseMetadata(metadataXML string) (*saml.EntityDescriptor, error) {
	metadataXML = strings.TrimSpace(metadataXML)
	if metadataXML == "" || len(metadataXML) > maxSAMLDocumentSize || strings.Contains(strings.ToUpper(metadataXML), "<!DOCTYPE") {
		return nil, errors.New("invalid SAML IdP metadata")
	}
	metadata, err := samlsp.ParseMetadata([]byte(metadataXML))
	if err != nil || metadata == nil || strings.TrimSpace(metadata.EntityID) == "" || len(metadata.IDPSSODescriptors) == 0 {
		return nil, errors.New("invalid SAML IdP metadata")
	}
	if !metadata.ValidUntil.IsZero() && !metadata.ValidUntil.After(time.Now()) {
		return nil, errors.New("SAML IdP metadata is expired")
	}
	return metadata, nil
}

func validateIDPMetadata(metadata *saml.EntityDescriptor, allowLoopbackHTTP bool) error {
	now := time.Now()
	validSigningCertificate := false
	validRedirectEndpoint := false
	for _, descriptor := range metadata.IDPSSODescriptors {
		for _, service := range descriptor.SingleSignOnServices {
			if service.Binding != saml.HTTPRedirectBinding {
				continue
			}
			endpoint, err := url.Parse(service.Location)
			if err != nil || endpoint.Host == "" || endpoint.User != nil {
				continue
			}
			if endpoint.Scheme == "https" || allowLoopbackHTTP && endpoint.Scheme == "http" && isLoopbackHost(endpoint.Hostname()) {
				validRedirectEndpoint = true
				break
			}
		}
		for _, descriptorKey := range descriptor.KeyDescriptors {
			if descriptorKey.Use != "" && descriptorKey.Use != "signing" {
				continue
			}
			for _, encodedCertificate := range descriptorKey.KeyInfo.X509Data.X509Certificates {
				encoded := strings.Join(strings.Fields(encodedCertificate.Data), "")
				raw, err := base64.StdEncoding.DecodeString(encoded)
				if err != nil {
					continue
				}
				certificate, err := x509.ParseCertificate(raw)
				if err != nil || now.Before(certificate.NotBefore) || !now.Before(certificate.NotAfter) {
					continue
				}
				switch publicKey := certificate.PublicKey.(type) {
				case *rsa.PublicKey:
					if publicKey.N.BitLen() >= 2048 {
						validSigningCertificate = true
					}
				case *ecdsa.PublicKey:
					if publicKey.Curve.Params().BitSize >= 256 {
						validSigningCertificate = true
					}
				}
				if validSigningCertificate {
					break
				}
			}
		}
	}
	if !validRedirectEndpoint {
		return errors.New("SAML IdP metadata has no secure HTTP-Redirect SSO endpoint")
	}
	if !validSigningCertificate {
		return errors.New("SAML IdP metadata has no currently valid strong signing certificate")
	}
	return nil
}

func strictHTTPSURL(value string) (*url.URL, error) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("absolute HTTPS URL required")
	}
	return parsed, nil
}

func parseLoopbackURL(value string) (url.URL, error) {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "localhost" {
		return url.URL{}, errors.New("local SAML URLs must use HTTP loopback")
	}
	return *parsed, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
