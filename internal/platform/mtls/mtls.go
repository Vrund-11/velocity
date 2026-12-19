package mtls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"
)

var ServiceNames = []string{"gateway", "wallet", "auth", "transfer", "notification", "webhook", "ops"}

func spiffeURI(service string) string {
	return "spiffe://velocity/ns/payments/sa/" + service
}

// GenerateDevCA generates an ECDSA P-256 CA + signed per-service leaf certs with DNS, localhost IP, and SPIFFE URI SANs.
func GenerateDevCA(outDir string, services ...string) error {
	if len(services) == 0 {
		services = ServiceNames
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	now := time.Now().UTC()
	caTmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "velocity-dev-ca", Organization: []string{"Velocity Payments"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return err
	}
	if err := writeCertAndKey(filepath.Join(outDir, "ca.crt"), filepath.Join(outDir, "ca.key"), caDER, caKey); err != nil {
		return err
	}

	for _, svc := range services {
		leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		leafSerial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
		uri, _ := url.Parse(spiffeURI(svc))
		leafTmpl := &x509.Certificate{
			SerialNumber: leafSerial,
			Subject:      pkix.Name{CommonName: svc, Organization: []string{"Velocity Payments"}},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(90 * 24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
			DNSNames:     []string{svc, svc + ".payments.svc.cluster.local", "localhost"},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			URIs:         []*url.URL{uri},
		}
		leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
		if err != nil {
			return err
		}
		if err := writeCertAndKey(filepath.Join(outDir, svc+".crt"), filepath.Join(outDir, svc+".key"), leafDER, leafKey); err != nil {
			return err
		}
	}
	return nil
}

func writeCertAndKey(certPath, keyPath string, der []byte, key *ecdsa.PrivateKey) error {
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		return err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	return os.WriteFile(keyPath, keyPEM, 0o600)
}

func loadPoolAndCert(caFile, certFile, keyFile string) (*x509.CertPool, tls.Certificate, error) {
	caBytes, err := os.ReadFile(caFile)
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf("read ca cert: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		return nil, tls.Certificate{}, errors.New("invalid CA PEM")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, tls.Certificate{}, fmt.Errorf("load keypair: %w", err)
	}
	return pool, cert, nil
}

func verifyPeerAllowed(chains [][]*x509.Certificate, allowedPeers []string) error {
	if len(chains) == 0 || len(chains[0]) == 0 {
		return errors.New("mtls: missing verified peer certificate")
	}
	if len(allowedPeers) == 0 {
		return nil
	}
	leaf := chains[0][0]
	for _, want := range allowedPeers {
		if slices.Contains(leaf.DNSNames, want) {
			return nil
		}
		wantURI := spiffeURI(want)
		for _, u := range leaf.URIs {
			if u.String() == wantURI {
				return nil
			}
		}
	}
	return fmt.Errorf("mtls: peer SANs %v not in allowlist %v", leaf.DNSNames, allowedPeers)
}

// ServerTLSConfig enforces TLS 1.3 + client certs + explicit SAN peer allowlisting.
func ServerTLSConfig(caFile, certFile, keyFile string, allowedPeers ...string) (*tls.Config, error) {
	pool, cert, err := loadPoolAndCert(caFile, certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		VerifyPeerCertificate: func(_ [][]byte, verifiedChains [][]*x509.Certificate) error {
			return verifyPeerAllowed(verifiedChains, allowedPeers)
		},
	}, nil
}

// ClientTLSConfig configures TLS 1.3 client mTLS verifying the target server's expected SAN identity.
func ClientTLSConfig(caFile, certFile, keyFile, expectedServerSAN string) (*tls.Config, error) {
	pool, cert, err := loadPoolAndCert(caFile, certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   expectedServerSAN,
		VerifyPeerCertificate: func(_ [][]byte, verifiedChains [][]*x509.Certificate) error {
			if expectedServerSAN == "" {
				return nil
			}
			return verifyPeerAllowed(verifiedChains, []string{expectedServerSAN})
		},
	}, nil
}
