package rpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/anaregdesign/knot/internal/transport"
)

type certificateKey struct{}

func WithIdentity(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
			http.Error(w, "verified client certificate required", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), certificateKey{}, r.TLS.PeerCertificates[0])))
	})
}

func replicaURI(cluster string, id uint32) string {
	return fmt.Sprintf("spiffe://knot/%s/replica/%d", cluster, id)
}

func identity(cert *x509.Certificate) string {
	if cert == nil || len(cert.URIs) != 1 {
		return ""
	}
	return cert.URIs[0].String()
}

func IsPublicClient(ctx context.Context, cluster string) bool {
	cert, _ := ctx.Value(certificateKey{}).(*x509.Certificate)
	name, ok := strings.CutPrefix(identity(cert), "spiffe://knot/"+cluster+"/client/")
	return ok && transport.NameOK(name)
}

func isPeer(ctx context.Context, cluster string, id uint32) bool {
	cert, _ := ctx.Value(certificateKey{}).(*x509.Certificate)
	return identity(cert) == replicaURI(cluster, id)
}

func CheckLocalCertificate(cert *x509.Certificate, cluster string, id uint32) error {
	if identity(cert) != replicaURI(cluster, id) {
		return errors.New("node certificate URI SAN does not match configured replica")
	}
	return nil
}

func peerTLS(base *tls.Config, cluster string, id uint32) *tls.Config {
	cfg := base.Clone()
	cfg.VerifyConnection = func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) == 0 || identity(s.PeerCertificates[0]) != replicaURI(cluster, id) {
			return fmt.Errorf("TLS identity does not match replica %d", id)
		}
		return nil
	}
	return cfg
}
