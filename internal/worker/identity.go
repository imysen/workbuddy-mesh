package worker

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"time"

	"workbuddymesh/internal/identity"
)

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func nodeIdentity(cfg Config) (tls.Certificate, error) {
	var zero tls.Certificate
	if err := os.MkdirAll(cfg.StateDir, 0700); err != nil {
		return zero, err
	}
	address, err := netip.ParseAddrPort(cfg.Listen)
	if err != nil {
		return zero, err
	}
	path := filepath.Join(cfg.StateDir, "identity.pem")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := identity.Create(cfg.NodeID, address.Addr(), path); err != nil {
			return zero, err
		}
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return zero, err
	}
	pair, err := tls.X509KeyPair(raw, raw)
	if err != nil {
		return zero, fmt.Errorf("解析节点身份: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return zero, err
	}
	if leaf.PublicKeyAlgorithm != x509.Ed25519 || leaf.Subject.CommonName != cfg.NodeID || len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(net.IP(address.Addr().AsSlice())) {
		return zero, errors.New("持久化身份与当前 nodeId 或监听 IP 不符；请核对配置，不会自动更换证书")
	}
	for _, role := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
		if err := validLeaf(leaf, role, time.Now()); err != nil {
			return zero, err
		}
	}
	pair.Leaf = leaf
	digest := fingerprint(leaf.Raw)
	if err := os.WriteFile(filepath.Join(cfg.StateDir, "certificate.sha256"), []byte(digest+"\n"), 0600); err != nil {
		return zero, err
	}
	log.Printf("nodeId=%s certificateSha256=%s", cfg.NodeID, digest)
	return pair, nil
}

func validLeaf(leaf *x509.Certificate, role x509.ExtKeyUsage, now time.Time) error {
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return errors.New("证书不在有效期")
	}
	if leaf.IsCA || leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 || !slices.Contains(leaf.ExtKeyUsage, role) || len(leaf.UnhandledCriticalExtensions) > 0 {
		return errors.New("证书用途无效")
	}
	return nil
}

func pinnedTLS(pair tls.Certificate, centerPin string, role x509.ExtKeyUsage) *tls.Config {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{pair}, SessionTicketsDisabled: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 || fingerprint(state.PeerCertificates[0].Raw) != centerPin {
				return errors.New("中控证书指纹不符")
			}
			return validLeaf(state.PeerCertificates[0], role, time.Now())
		},
	}
	if role == x509.ExtKeyUsageServerAuth {
		// 中控使用自签证书，以上回调固定 DER 摘要并逐次验证时间和用途，不依赖公共 CA。
		cfg.InsecureSkipVerify = true
	} else {
		cfg.ClientAuth = tls.RequireAnyClientCert
	}
	return cfg
}
