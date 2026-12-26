package mitm

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"time"
)

// Port of 9router src/mitm/cert/{rootCA,generate}.js.

// rootCACN names the CA in the trust stores.
const rootCACN = "9Router MITM Root CA"

// certExpired reports a certificate that is unreadable or ends within 30 days.
func certExpired(path string) bool {
	c, err := readCert(path)
	return err != nil || c.NotAfter.Before(time.Now().Add(30*24*time.Hour))
}

func readCert(path string) (*x509.Certificate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, errors.New("no certificate in " + path)
	}
	return x509.ParseCertificate(p.Bytes)
}

// generateRootCA creates the CA once and again when it expires. The private
// key is readable by its owner only (the original left it world-readable).
func (d Dir) generateRootCA() error {
	if exists(d.rootKey()) && !certExpired(d.rootCert()) {
		return nil
	}
	if err := d.ensure(); err != nil {
		return err
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: rootCACN, Organization: []string{"9Router"}, Country: []string{"US"}},
		NotBefore:             now,
		NotAfter:              now.AddDate(10, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	_ = os.Remove(d.rootKey())
	if err := os.WriteFile(d.rootKey(), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(d.rootCert(), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func (d Dir) loadRootCA() (*tls.Certificate, error) {
	c, err := tls.LoadX509KeyPair(d.rootCert(), d.rootKey())
	if err != nil {
		return nil, fmt.Errorf("Root CA not found: %w", err)
	}
	if c.Leaf == nil {
		if c.Leaf, err = x509.ParseCertificate(c.Certificate[0]); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

// leafCert issues a one-year certificate for domain and *.domain, with the CA
// appended to the chain.
func leafCert(domain string, root *tls.Certificate) (*tls.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: domain},
		NotBefore:             now,
		NotAfter:              now.AddDate(1, 0, 0),
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:              []string{domain, "*." + domain},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, root.Leaf, &key.PublicKey, root.PrivateKey)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der, root.Certificate[0]}, PrivateKey: key}, nil
}
