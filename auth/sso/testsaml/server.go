// Copyright 2026 Sneat.app

// Package testsaml provides an in-process SAML IdP used only by local and
// browser tests. Production code uses customer IdP metadata.
package testsaml

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"encoding/xml"
	"html/template"
	"math/big"
	"net/http"
	"net/url"
	"time"

	"github.com/crewjam/saml/samlidp"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"
	"golang.org/x/crypto/bcrypt"
)

const (
	AliceUsername = "alice"
	AlicePassword = "alice-saml-password"
	AliceEmail    = "alice@acme.test"
)

var (
	rsaGenerateKey        = rsa.GenerateKey
	x509CreateCertificate = x509.CreateCertificate
	x509ParseCertificate  = x509.ParseCertificate
	signingMaterialSeam   = SigningMaterial
	storePut              = func(s *samlidp.MemoryStore, key string, value any) error {
		return s.Put(key, value)
	}
	bcryptGenerateFromPwd = bcrypt.GenerateFromPassword
	samlidpNew            = samlidp.New
	xmlMarshalIndent      = xml.MarshalIndent
)

func SigningMaterial(commonName string) (privateKeyPEM, certificatePEM []byte, privateKey *rsa.PrivateKey, certificate *x509.Certificate, err error) {
	privateKey, err = rsaGenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: commonName},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(2, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	certificate, err = x509ParseCertificate(der)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	privateKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	certificatePEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return privateKeyPEM, certificatePEM, privateKey, certificate, nil
}

func NewIDP(baseURL string, spMetadataXML []byte) (http.Handler, []byte, error) {
	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		return nil, nil, err
	}
	_, _, privateKey, certificate, err := signingMaterialSeam("Acme test SAML IdP")
	if err != nil {
		return nil, nil, err
	}
	spMetadata, err := samlsp.ParseMetadata(spMetadataXML)
	if err != nil {
		return nil, nil, err
	}
	for i := range spMetadata.SPSSODescriptors {
		spMetadata.SPSSODescriptors[i].AuthnRequestsSigned = nil
	}
	store := &samlidp.MemoryStore{}
	if err = storePut(store, "/services/datatug", samlidp.Service{Name: "DataTug", Metadata: *spMetadata}); err != nil {
		return nil, nil, err
	}
	hashedPassword, err := bcryptGenerateFromPwd([]byte(AlicePassword), bcrypt.MinCost)
	if err != nil {
		return nil, nil, err
	}
	if err = storePut(store, "/users/"+AliceUsername, samlidp.User{
		Name: AliceUsername, HashedPassword: hashedPassword, Email: AliceEmail,
		CommonName: "Alice Acme", GivenName: "Alice", Surname: "Acme",
	}); err != nil {
		return nil, nil, err
	}
	idp, err := samlidpNew(samlidp.Options{
		URL: *parsedURL, Key: privateKey, Signer: privateKey, Certificate: certificate,
		Store: store, LoginFormTemplate: loginTemplate,
	})
	if err != nil {
		return nil, nil, err
	}
	idp.IDP.SignatureMethod = dsig.RSASHA256SignatureMethod
	metadata, err := xmlMarshalIndent(idp.IDP.Metadata(), "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return idp, append([]byte(xml.Header), metadata...), nil
}

var loginTemplate = template.Must(template.New("saml-login").Parse(`<!doctype html>
<html><body><main>
<h1>Acme SAML identity provider</h1>
{{if .Toast}}<p role="alert">{{.Toast}}</p>{{end}}
<form method="post" action="./sso">
<input type="hidden" name="SAMLRequest" value="{{.SAMLRequest}}">
<input type="hidden" name="RelayState" value="{{.RelayState}}">
<label>Username <input name="user" autocomplete="username"></label>
<label>Password <input name="password" type="password" autocomplete="current-password"></label>
<button type="submit">Sign in with SAML</button>
</form>
</main></body></html>`))
