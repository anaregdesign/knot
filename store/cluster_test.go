package store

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
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/anaregdesign/knot/pb/knot/peer/v1/peerv1connect"
	"github.com/anaregdesign/knot/pb/knot/v1/knotv1connect"
	"github.com/anaregdesign/knot/pb/transport"
	"github.com/anaregdesign/knot/sdk"
	"github.com/anaregdesign/knot/store/internal/config"
	"github.com/anaregdesign/knot/store/internal/core"
)

const testCluster = "fixture"

type certificateFiles struct{ ca, cert, key string }

type testPKI struct {
	dir  string
	ca   *x509.Certificate
	key  *ecdsa.PrivateKey
	next int64
}

func newTestPKI(t testing.TB) *testPKI {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Knot test CA"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	writePEM(t, filepath.Join(dir, "ca.pem"), "CERTIFICATE", der)
	return &testPKI{dir, ca, key, 2}
}

func writePEM(t testing.TB, name, kind string, data []byte) {
	t.Helper()
	if err := os.WriteFile(name, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (p *testPKI) issue(t testing.TB, role string) certificateFiles {
	t.Helper()
	return p.issueForCluster(t, testCluster, role)
}

func (p *testPKI) issueForCluster(t testing.TB, cluster, role string) certificateFiles {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := url.Parse("spiffe://knot/" + cluster + "/" + role)
	if err != nil {
		t.Fatal(err)
	}
	serial := p.next
	p.next++
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(serial), NotBefore: p.ca.NotBefore, NotAfter: p.ca.NotAfter,
		URIs: []*url.URL{uri}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		DNSNames: []string{"localhost"}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, p.ca, &key.PublicKey, p.key)
	if err != nil {
		t.Fatal(err)
	}
	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	files := certificateFiles{
		ca: filepath.Join(p.dir, "ca.pem"), cert: filepath.Join(p.dir, fmt.Sprintf("%d.pem", serial)),
		key: filepath.Join(p.dir, fmt.Sprintf("%d-key.pem", serial)),
	}
	writePEM(t, files.cert, "CERTIFICATE", der)
	writePEM(t, files.key, "PRIVATE KEY", rawKey)
	return files
}

func listenLocal(t testing.TB) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func testConfig(t testing.TB, files certificateFiles, peers []string, self int) config.Config {
	t.Helper()
	return config.Config{Cluster: testCluster, Member: uint32(self), Peers: peers,
		CA: files.ca, Cert: files.cert, Key: files.key, DB: filepath.Join(t.TempDir(), "db"), Bootstrap: true,
		PhaseTimeout: time.Second, RepairInterval: 30 * time.Millisecond, PeerBackoff: 50 * time.Millisecond,
		RepairPage: 2, CompactMode: "off"}
}

func testTLS(t testing.TB, files certificateFiles) *tls.Config {
	t.Helper()
	cfg, err := sdk.LoadTLS(files.ca, files.cert, files.key)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func testClient(t testing.TB, files certificateFiles, endpoints ...string) *sdk.Client {
	t.Helper()
	c, err := sdk.New(endpoints, testTLS(t, files))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)
	return c
}

type testFaults struct {
	isolated      atomic.Int32 // One plus the isolated replica ID; zero leaves all links open.
	loseApply     atomic.Bool
	duplicate     atomic.Bool
	replayedApply atomic.Int64
	putCalls      atomic.Int64
	blockedRepair atomic.Int64
}

func (f *testFaults) wrap(next http.Handler, target int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == knotv1connect.StoreServicePutProcedure {
			f.putCalls.Add(1)
		}
		apply := r.URL.Path == peerv1connect.PeerServiceApplyProcedure
		if strings.HasPrefix(r.URL.Path, "/knot.peer.v1.PeerService/") {
			if isolated := int(f.isolated.Load()) - 1; isolated >= 0 {
				var sender int = -1
				if r.TLS != nil && len(r.TLS.PeerCertificates) > 0 && len(r.TLS.PeerCertificates[0].URIs) > 0 {
					sender, _ = strconv.Atoi(filepath.Base(r.TLS.PeerCertificates[0].URIs[0].Path))
				}
				if isolated == target || isolated == sender {
					if isolated == target && r.URL.Path == peerv1connect.PeerServiceRepairProcedure {
						f.blockedRepair.Add(1)
					}
					http.Error(w, "partition fixture", http.StatusServiceUnavailable)
					return
				}
			}
			if apply && f.loseApply.Load() {
				http.Error(w, "dropped apply fixture", http.StatusServiceUnavailable)
				return
			}
		}
		if apply && f.duplicate.Load() {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "read fixture request", http.StatusInternalServerError)
				return
			}
			replay := r.Clone(r.Context())
			replay.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(httptest.NewRecorder(), replay)
			timer := time.NewTimer(3 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			f.replayedApply.Add(1)
		}
		next.ServeHTTP(w, r)
	})
}

type testStores struct {
	nodes     [3]*node
	stop      [3]func()
	endpoints []string
	clients   [3]*sdk.Client
	identity  certificateFiles
	replicas  [3]certificateFiles
	pki       *testPKI
	faults    testFaults
}

func startTestStores(t testing.TB) *testStores {
	t.Helper()
	return startTestStoresWith(t, 0, nil)
}

func startTestStoresWith(t testing.TB, repairInterval time.Duration, wrap func(int, http.Handler) http.Handler) *testStores {
	t.Helper()
	pki := newTestPKI(t)
	s := &testStores{identity: pki.issue(t, "client/test"), pki: pki}
	var sockets [3]net.Listener
	for i := range sockets {
		sockets[i] = listenLocal(t)
		s.endpoints = append(s.endpoints, "https://"+sockets[i].Addr().String())
	}
	for i, l := range sockets {
		s.replicas[i] = pki.issue(t, fmt.Sprintf("replica/%d", i))
		ctx, cancel := context.WithCancel(t.Context())
		t.Cleanup(cancel)
		cfg := testConfig(t, s.replicas[i], s.endpoints, i)
		if repairInterval != 0 {
			cfg.RepairInterval = repairInterval
		}
		n, err := openNode(ctx, cfg, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		n.server.Handler = s.faults.wrap(n.server.Handler, i)
		if wrap != nil {
			n.server.Handler = wrap(i, n.server.Handler)
		}
		s.nodes[i] = n
		done := make(chan error, 1)
		go func() { done <- n.serve(ctx, l) }()
		s.stop[i] = sync.OnceFunc(func() {
			cancel()
			if err := errors.Join(<-done, n.close()); err != nil {
				t.Error(err)
			}
		})
		t.Cleanup(s.stop[i])
		s.clients[i] = testClient(t, s.identity, s.endpoints[i])
	}
	return s
}

func await(t testing.TB, description string, check func() bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !check() {
		select {
		case <-deadline.C:
			t.Fatalf("never observed %s", description)
		case <-tick.C:
		}
	}
}

func TestThreeStorePartitionAndRepair(t *testing.T) {
	s := startTestStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	read := func(replica int, key string, want bool) {
		t.Helper()
		val, present, err := s.clients[replica].Read(ctx, "tests", []byte(key))
		if err != nil || present != want || len(val) != 0 {
			t.Fatalf("read %q via %d: payload %q, present=%v, err=%v", key, replica, val, present, err)
		}
	}
	read(0, "gone", false)
	if err := s.clients[1].Put(ctx, "tests", []byte("gone"), nil); err != nil {
		t.Fatal(err)
	}
	read(2, "gone", true)
	s.faults.isolated.Store(3)
	var outcome *sdk.MutationError
	if err := s.clients[2].Put(ctx, "tests", []byte("rejected"), nil); !errors.As(err, &outcome) || outcome.Unknown {
		t.Fatalf("partitioned mutation should be explicitly rejected: %v", err)
	}
	if _, _, err := s.clients[2].Read(ctx, "tests", []byte("gone")); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("partitioned replica returned stale success or wrong error: %v", err)
	}
	failover := testClient(t, s.identity, s.endpoints[2], s.endpoints[0])
	if _, present, err := failover.Read(ctx, "tests", []byte("gone")); err != nil || !present {
		t.Fatalf("read failover: present=%v, err=%v", present, err)
	}
	if err := s.clients[0].Put(ctx, "tests", []byte("empty"), nil); err != nil {
		t.Fatal(err)
	}
	if err := s.clients[1].Delete(ctx, "tests", []byte("gone")); err != nil {
		t.Fatal(err)
	}
	read(0, "gone", false)
	empty := core.Key{Space: "tests", Bytes: []byte("empty")}
	if e, err := s.nodes[2].db.Sample(ctx, empty); err != nil || e.Tag != 0 {
		t.Fatalf("isolated replica already held the new value: %+v, %v", e, err)
	}
	gone := core.Key{Space: "tests", Bytes: []byte("gone")}
	wantValue, valueErr := s.nodes[0].db.Sample(ctx, empty)
	wantTombstone, tombErr := s.nodes[1].db.Sample(ctx, gone)
	if valueErr != nil || tombErr != nil || !wantValue.Present || wantValue.Tag == 0 ||
		wantTombstone.Present || wantTombstone.Tag == 0 {
		t.Fatalf("invalid source snapshots: %+v/%v, %+v/%v", wantValue, valueErr, wantTombstone, tombErr)
	}
	await(t, "a Repair refused by the isolated destination", func() bool {
		return s.faults.blockedRepair.Load() > 0
	})
	s.faults.isolated.Store(0)
	await(t, "a later probe and original-tag background catch-up", func() bool {
		present, e1 := s.nodes[2].db.Sample(ctx, empty)
		deleted, e2 := s.nodes[2].db.Sample(ctx, gone)
		return e1 == nil && e2 == nil && present.Equal(wantValue) && deleted.Equal(wantTombstone)
	})
	for _, n := range s.nodes {
		e, err := n.db.Sample(ctx, core.Key{Space: "tests", Bytes: []byte("rejected")})
		if err != nil || e.Tag != 0 {
			t.Fatalf("known rejection left a tag on replica %d: %+v, %v", n.config.Member, e, err)
		}
	}
	read(2, "empty", true)
	read(2, "gone", false)
}

func TestTLSRolesAndUnknownMutation(t *testing.T) {
	s := startTestStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	wrongRole := testClient(t, s.replicas[1], s.endpoints[0])
	if _, _, err := wrongRole.Read(ctx, "tests", nil); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("public read accepted a peer role: %v", err)
	}
	client := testClient(t, s.identity, s.endpoints...)
	s.faults.loseApply.Store(true)
	before := s.faults.putCalls.Load()
	var failure *sdk.MutationError
	if err := client.Put(ctx, "tests", nil, []byte("possibly applied")); !errors.As(err, &failure) || !failure.Unknown {
		t.Fatalf("failed apply lacks unknown outcome: %v", err)
	}
	if got := s.faults.putCalls.Load() - before; got != 1 {
		t.Fatalf("SDK sent %d mutation RPCs for one invocation", got)
	}
	attempted := s.faults.putCalls.Load()
	if err := client.Put(ctx, "", nil, nil); !errors.As(err, &failure) || failure.Unknown || s.faults.putCalls.Load() != attempted {
		t.Fatalf("invalid local input reached the wire or had unknown outcome: %v", err)
	}
	s.faults.loseApply.Store(false)
	metrics := transport.HTTPClient(testTLS(t, s.identity))
	t.Cleanup(metrics.CloseIdleConnections)
	req, err := http.NewRequestWithContext(ctx, "GET", s.endpoints[0]+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := metrics.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("metrics returned %v, %v", res.StatusCode, err)
	}
	for _, want := range []string{
		"knot_quorum_wait_seconds_count", "knot_tarp_call_seconds_count",
		"knot_tarp_cache_hits_total", "knot_tarp_cache_misses_total", "knot_tarp_automatic_unlinked_bytes_total",
	} {
		if !bytes.Contains(body, []byte(want)) {
			t.Errorf("metrics omitted %s", want)
		}
	}
}
