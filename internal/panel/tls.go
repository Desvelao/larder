package panel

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
	"io/fs"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"server-backup/internal/version"
)

// Certificate returns the panel's server certificate, signed by a private CA
// that is created in dir on first use. Browsers trust the CA
// (dir/ca.crt) once.
func Certificate(dir string, names []string) (tls.Certificate, error) {
	var none tls.Certificate
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return none, err
	}
	caCert, caKey := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key")
	names = append([]string{"localhost", "127.0.0.1"}, names...)
	ca, err := tls.LoadX509KeyPair(caCert, caKey)
	if errors.Is(err, fs.ErrNotExist) {
		template := &x509.Certificate{
			Subject:  pkix.Name{CommonName: version.Name + " private CA"},
			NotAfter: time.Now().AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageCertSign, MaxPathLenZero: true,
		}
		constrain(template, names)
		if err := issue(caCert, caKey, template, nil); err != nil {
			return none, err
		}
		ca, err = tls.LoadX509KeyPair(caCert, caKey)
	}
	if err != nil {
		return none, fmt.Errorf("cannot load the CA: %w", err)
	}
	for _, n := range names {
		if !permitted(ca.Leaf, n) {
			log.Printf("TLS: %s is outside the names the certificate authority may sign; devices will refuse it until the CA is replaced (see INSTALL.md)", n)
		}
	}

	srvCert, srvKey := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	if srv, err := tls.LoadX509KeyPair(srvCert, srvKey); err == nil && covers(srv.Leaf, ca.Leaf, names) {
		return srv, nil
	}
	template := &x509.Certificate{
		Subject:  pkix.Name{CommonName: version.Name},
		NotAfter: time.Now().AddDate(0, 0, 397),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, n)
		}
	}
	if err := issue(srvCert, srvKey, template, &ca); err != nil {
		return none, err
	}
	return tls.LoadX509KeyPair(srvCert, srvKey)
}

// lanDomains and lanRanges are what any CA made here may sign besides the
// names configured when it was made: home network names and addresses. A
// stolen ca.key then cannot impersonate public sites.
var (
	lanDomains = []string{"localhost", "local", "lan", "home.arpa", "internal"}
	lanRanges  = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8",
		"169.254.0.0/16", "::1/128", "fc00::/7", "fe80::/10"}
)

// constrain limits a new CA to LAN names and addresses and to names.
func constrain(ca *x509.Certificate, names []string) {
	ca.PermittedDNSDomainsCritical = true
	ca.PermittedDNSDomains = slices.Clone(lanDomains)
	for _, r := range lanRanges {
		_, n, _ := net.ParseCIDR(r)
		ca.PermittedIPRanges = append(ca.PermittedIPRanges, n)
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			if !permitted(ca, n) {
				bits := 8 * len(ip.To16())
				if v4 := ip.To4(); v4 != nil {
					ip, bits = v4, 32
				}
				ca.PermittedIPRanges = append(ca.PermittedIPRanges, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
			}
		} else if !permitted(ca, n) {
			ca.PermittedDNSDomains = append(ca.PermittedDNSDomains, n)
		}
	}
}

// permitted reports whether a CA's name constraints allow name. A CA without
// constraints (made by an older version) allows everything.
func permitted(ca *x509.Certificate, name string) bool {
	if ip := net.ParseIP(name); ip != nil {
		return len(ca.PermittedIPRanges) == 0 && len(ca.PermittedDNSDomains) == 0 ||
			slices.ContainsFunc(ca.PermittedIPRanges, func(r *net.IPNet) bool { return r.Contains(ip) })
	}
	if len(ca.PermittedDNSDomains) == 0 && len(ca.PermittedIPRanges) == 0 {
		return true
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	return slices.ContainsFunc(ca.PermittedDNSDomains, func(d string) bool {
		d = strings.ToLower(d)
		return name == d || strings.HasSuffix(name, "."+d)
	})
}

// certificateCheck is how often a running panel looks whether its certificate
// needs renewing.
const certificateCheck = 24 * time.Hour

// Certificates serves the certificate of Certificate, renewing it while the
// panel runs: a server may not be restarted for years.
type Certificates struct {
	dir   string
	names []string

	mu      sync.Mutex
	cert    tls.Certificate
	checked time.Time
}

// NewCertificates loads or creates the certificate for names.
func NewCertificates(dir string, names []string) (*Certificates, error) {
	cert, err := Certificate(dir, names)
	if err != nil {
		return nil, err
	}
	return &Certificates{dir: dir, names: names, cert: cert, checked: time.Now()}, nil
}

// Get is a tls.Config.GetCertificate.
func (c *Certificates) Get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.checked) >= certificateCheck {
		c.checked = time.Now()
		// The old certificate is better than none if renewing fails.
		if cert, err := Certificate(c.dir, c.names); err != nil {
			log.Printf("TLS: cannot renew the certificate: %v", err)
		} else {
			c.cert = cert
		}
	}
	cert := c.cert
	return &cert, nil
}

// covers reports whether cert is still good for every name for 30 more days.
func covers(cert, ca *x509.Certificate, names []string) bool {
	if cert == nil || time.Until(cert.NotAfter) < 30*24*time.Hour || cert.CheckSignatureFrom(ca) != nil {
		return false
	}
	return !slices.ContainsFunc(names, func(n string) bool { return cert.VerifyHostname(n) != nil })
}

func issue(certPath, keyPath string, template *x509.Certificate, ca *tls.Certificate) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	template.SerialNumber, err = rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	template.NotBefore = time.Now().Add(-time.Hour)
	parent, signer := template, any(key)
	if ca != nil {
		parent, signer = ca.Leaf, ca.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, signer)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}
