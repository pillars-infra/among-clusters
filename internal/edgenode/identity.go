package edgenode

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net/url"
	"time"
)

const (
	nodeCertificateLifetime  = 90 * 24 * time.Hour
	relayCertificateLifetime = 30 * 24 * time.Hour
	relayPath                = "/relay"
	nodePath                 = "/node/"
)

func spiffe(trustDomain, path string) *url.URL {
	return &url.URL{Scheme: "spiffe", Host: trustDomain, Path: path}
}
func serial() (*big.Int, error) { return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127)) }

func newAuthority(trustDomain string, now time.Time) (certificateDER []byte, key ed25519.PrivateKey, err error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	number, err := serial()
	if err != nil {
		return nil, nil, err
	}
	template := &x509.Certificate{SerialNumber: number, Subject: pkix.Name{CommonName: trustDomain + " edge node authority"},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true,
		MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	return der, private, err
}

func issue(authority *x509.Certificate, key ed25519.PrivateKey, id *url.URL, public ed25519.PublicKey, usage x509.ExtKeyUsage, lifetime time.Duration, now time.Time) ([]byte, error) {
	number, err := serial()
	if err != nil {
		return nil, err
	}
	return x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: number, Subject: pkix.Name{CommonName: id.String()},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.Add(lifetime), URIs: []*url.URL{id}, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}, authority, public, key)
}

func fingerprint(der []byte) string { sum := sha256.Sum256(der); return hex.EncodeToString(sum[:]) }
func certificatePEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
func parseCertificatePEM(raw []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, errors.New("invalid certificate")
	}
	return x509.ParseCertificate(block.Bytes)
}

// verifyRelay replaces web PKI with the CA pinned by the invitation.
func verifyRelay(caSHA256 string) func(tls.ConnectionState) error {
	return func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) != 2 || fingerprint(state.PeerCertificates[1].Raw) != caSHA256 {
			return errors.New("the relay is not the one named in the invitation")
		}
		roots := x509.NewCertPool()
		roots.AddCert(state.PeerCertificates[1])
		leaf := state.PeerCertificates[0]
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
			return err
		}
		if len(leaf.URIs) != 1 || leaf.URIs[0].Path != relayPath {
			return errors.New("the certificate does not belong to a relay")
		}
		return nil
	}
}
