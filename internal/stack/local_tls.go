package stack

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	localTLSDir   = ".ship-stack/tls"
	localTLSMount = "/etc/ship-stack/local-tls"
	caddyCA       = "/data/caddy/pki/authorities/local/root.crt"
)

func localHosts(config Config) []string {
	var hosts []string
	for _, route := range config.Routes {
		if route.TLS == "local" {
			hosts = append(hosts, route.Host)
		}
	}
	return hosts
}

type localAuthority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func readLocalAuthority(path string) (localAuthority, error) {
	data, err := optionalFile(path)
	if err != nil {
		return localAuthority{}, err
	}
	if data == nil {
		return localAuthority{}, os.ErrNotExist
	}
	keyPair, err := tls.X509KeyPair(data, data)
	if err != nil {
		return localAuthority{}, err
	}
	key, validKey := keyPair.PrivateKey.(*ecdsa.PrivateKey)
	if !validKey || !keyPair.Leaf.IsCA {
		return localAuthority{}, errors.New("invalid development certificate authority")
	}
	return localAuthority{cert: keyPair.Leaf, key: key}, nil
}

func createLocalAuthority(dir, path string, now time.Time) (localAuthority, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return localAuthority{}, err
	}
	template := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "Ship Stack Development CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return localAuthority{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return localAuthority{}, err
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})...)
	if err := writeAtomic(dir, path, data, 0o600); err != nil {
		return localAuthority{}, err
	}
	return readLocalAuthority(path)
}

func prepareLocalTLS(root string, hosts []string) ([]byte, error) {
	dir := filepath.Join(root, filepath.FromSlash(localTLSDir))
	sites := filepath.Join(dir, "sites")
	if err := ensureDir(root, sites); err != nil {
		return nil, err
	}
	lock := filepath.Join(dir, ".lock")
	if err := os.Mkdir(lock, 0o700); err != nil {
		return nil, fmt.Errorf("prepare local TLS: %w", err)
	}
	defer os.Remove(lock)
	path := filepath.Join(dir, "authority.pem")
	now := time.Now()
	ca, err := readLocalAuthority(path)
	if errors.Is(err, os.ErrNotExist) {
		ca, err = createLocalAuthority(dir, path, now)
	}
	if err != nil {
		return nil, fmt.Errorf("load local certificate authority: %w", err)
	}
	if ca.cert.NotAfter.Before(now.AddDate(0, 0, 14)) {
		return nil, errors.New("the development certificate authority is expiring; move .ship-stack/tls aside and run ./ship up to create a new authority")
	}
	var revision bytes.Buffer
	for _, host := range hosts {
		cert, err := ca.ensureSite(sites, host, now)
		if err != nil {
			return nil, fmt.Errorf("local TLS for %s: %w", host, err)
		}
		revision.Write(cert)
	}
	return revision.Bytes(), nil
}

func (a localAuthority) ensureSite(dir, host string, now time.Time) ([]byte, error) {
	certPath, keyPath := filepath.Join(dir, host+".crt"), filepath.Join(dir, host+".key")
	cert, err := optionalFile(certPath)
	if err != nil {
		return nil, err
	}
	keyData, err := optionalFile(keyPath)
	if err != nil {
		return nil, err
	}
	if pair, err := tls.X509KeyPair(cert, keyData); err == nil {
		roots := x509.NewCertPool()
		roots.AddCert(a.cert)
		if _, err := pair.Leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, CurrentTime: now.AddDate(0, 0, 14)}); err == nil {
			return cert, nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		DNSNames:  []string{host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 3, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if a.cert.NotAfter.Before(template.NotAfter) {
		template.NotAfter = a.cert.NotAfter
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(dir, keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return nil, err
	}
	cert = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert, writeAtomic(dir, certPath, cert, 0o644)
}

func (p *Project) DevelopmentCA(ctx context.Context, docker Docker) ([]byte, error) {
	config := p.Config.ForEnvironment(Development)
	if len(localHosts(config)) == 0 && config.Proxy.Caddyfile == "" {
		return nil, errors.New("no development route uses local TLS")
	}
	if config.Proxy.Provider == "caddy" {
		data, err := docker.ComposeCapture(ctx, "exec", "-T", ProxyName, "cat", caddyCA)
		if err != nil {
			return nil, fmt.Errorf("run ./ship up to start Caddy and issue its local CA: %w", err)
		}
		block, _ := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("Caddy did not return a PEM certificate")
		}
		return pem.EncodeToMemory(block), nil
	}
	ca, err := readLocalAuthority(filepath.Join(p.Dir, filepath.FromSlash(localTLSDir), "authority.pem"))
	if err != nil {
		return nil, fmt.Errorf("run ./ship up to initialize the development CA: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw}), nil
}
