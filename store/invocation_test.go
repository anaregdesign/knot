package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	peerv1 "github.com/anaregdesign/knot/pb/knot/peer/v1"
	"github.com/anaregdesign/knot/pb/knot/peer/v1/peerv1connect"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/pb/knot/v1/knotv1connect"
	"github.com/anaregdesign/knot/pb/transport"
	"github.com/anaregdesign/knot/sdk"
	"github.com/anaregdesign/knot/store/internal/core"
	"github.com/anaregdesign/knot/store/internal/rpc"
	"google.golang.org/protobuf/proto"
)

type unavailableSampler struct{ core.Local }

func (unavailableSampler) Sample(context.Context, core.Key) (core.Entry, error) {
	return core.Entry{}, core.ErrUnavailable
}

func TestAuthenticatedSlots(t *testing.T) {
	s := startTestStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, tt := range []struct {
		name  string
		files certificateFiles
	}{
		{"client-role", s.identity},
		{"other-slot", s.replicas[0]},
		{"other-cluster-same-ca", s.pki.issueForCluster(t, "other", "replica/1")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := transport.HTTPClient(testTLS(t, tt.files))
			defer h.CloseIdleConnections()
			peer := peerv1connect.NewPeerServiceClient(h, s.endpoints[2])
			_, err := peer.Query(ctx, connect.NewRequest(&peerv1.QueryRequest{
				Token: &peerv1.Token{SenderId: 1, OperationId: make([]byte, 16)},
				Key:   &knotv1.Key{Keyspace: "bound"},
			}))
			if connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatalf("unexpected identity result: %v", err)
			}
		})
	}
	slot1 := s.nodes[0].peers[1]
	duplicate := rpc.NewPeer(testTLS(t, s.replicas[0]), testCluster, s.endpoints[1], 0, 2, time.Second)
	defer duplicate.Close()
	key := core.Key{Space: "bound"}
	read := func(secondSlot *rpc.PeerClient) error {
		t.Helper()
		c, err := core.NewCoordinator(0, unavailableSampler{}, []core.Peer{nil, slot1, secondSlot}, time.Second, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Read(ctx, key)
		return err
	}
	if err := read(duplicate); !errors.Is(err, core.ErrUnavailable) {
		t.Fatalf("one authenticated replica filled both slots: %v", err)
	}
	if err := read(s.nodes[0].peers[2]); err != nil {
		t.Fatalf("two distinct authenticated members did not form a quorum: %v", err)
	}
}

func TestPeerStreamsKeepExactContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type stream struct {
		remote string
		proto  int
	}
	first, other := make(chan stream, 1), make(chan stream, 2)
	release := make(chan struct{})
	op := core.Operation{42}
	applyReply, err := proto.Marshal(&peerv1.ApplyResponse{
		Receipt: &peerv1.Receipt{Token: &peerv1.Token{OperationId: op[:]}, ReplicaId: 1}, DurableTag: 7,
	})
	if err != nil {
		t.Fatal(err)
	}
	var queryCount atomic.Uint32
	var wrongPhase atomic.Bool
	s := startTestStoresWith(t, 0, func(i int, next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if i == 1 {
				switch r.URL.Path {
				case peerv1connect.PeerServiceQueryProcedure:
					if wrongPhase.Load() {
						w.Header().Set("Content-Type", "application/proto")
						if _, err := w.Write(applyReply); err != nil {
							t.Error(err)
						}
						return
					}
					if queryCount.Add(1) == 1 {
						first <- stream{r.RemoteAddr, r.ProtoMajor}
						select {
						case <-release:
						case <-ctx.Done():
							return
						}
					} else {
						other <- stream{r.RemoteAddr, r.ProtoMajor}
					}
				case peerv1connect.PeerServiceApplyProcedure:
					other <- stream{r.RemoteAddr, r.ProtoMajor}
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	const spaceA, spaceB = "\u00e9", "e\u0301"
	key := []byte{0, 0xff}
	old := core.Entry{Tag: 5, Present: true, Value: []byte("A")}
	if _, err := s.nodes[1].db.Apply(ctx, core.Key{Space: spaceA, Bytes: key}, old); err != nil {
		t.Fatal(err)
	}
	peer := rpc.NewPeer(testTLS(t, s.replicas[0]), testCluster, s.endpoints[1], 0, 1, time.Second)
	defer peer.Close()
	type result struct {
		entry core.Entry
		err   error
	}
	firstResult := make(chan result, 1)
	go func() {
		entry, err := peer.Query(ctx, op, core.Key{Space: spaceA, Bytes: key})
		firstResult <- result{entry, err}
	}()
	var held stream
	select {
	case held = <-first:
	case <-ctx.Done():
		t.Fatal("first Query did not reach the TLS server")
	}
	newKey := core.Key{Space: spaceB, Bytes: key}
	newEntry := core.Entry{Tag: 7, Present: false}
	if floor, err := peer.Apply(ctx, op, newKey, newEntry); err != nil || floor != newEntry.Tag {
		t.Fatalf("Apply could not certify on its own stream: %d, %v", floor, err)
	}
	if got, err := peer.Query(ctx, op, newKey); err != nil || !got.Equal(newEntry) {
		t.Fatalf("second Query consumed the wrong stream or key: %+v, %v", got, err)
	}
	close(release)
	if got := <-firstResult; got.err != nil || !got.entry.Equal(old) {
		t.Fatalf("first Query consumed the wrong stream or key: %+v, %v", got.entry, got.err)
	}
	for range 2 {
		if got := <-other; got != held || got.proto != 2 {
			t.Fatalf("fixture did not multiplex over one HTTP/2 connection: %+v, %+v", held, got)
		}
	}
	wrongPhase.Store(true)
	if _, err := peer.Query(ctx, op, newKey); !errors.Is(err, core.ErrInvalid) {
		t.Fatalf("an Apply receipt supplied a Query sample: %v", err)
	}
}

func TestMutationDeadlineCanPrecedeDispatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	entered, release, handled := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	s := startTestStoresWith(t, 0, func(i int, next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if i != 0 || r.URL.Path != knotv1connect.StoreServicePutProcedure {
				next.ServeHTTP(w, r)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return
			}
			request := r.Clone(ctx)
			request.Body = io.NopCloser(bytes.NewReader(body))
			response := httptest.NewRecorder()
			next.ServeHTTP(response, request)
			handled <- response.Code
		})
	})
	client := testClient(t, s.identity, s.endpoints...)
	key := core.Key{Space: "delayed", Bytes: []byte{0xff}}
	rejected := historyOperation{start: 1, end: 2, value: registerValue{"rejected", true}}
	s.faults.isolated.Store(3)
	var failure *sdk.MutationError
	err := s.clients[2].Put(ctx, key.Space, key.Bytes, []byte(rejected.value.bytes))
	if !errors.As(err, &failure) || failure.Unknown {
		t.Fatalf("isolated Put was not explicitly rejected: %v", err)
	}
	history := recordMutation(t, nil, rejected, err)
	s.faults.isolated.Store(0)
	if _, present, err := s.clients[0].Read(ctx, key.Space, key.Bytes); err != nil || present {
		t.Fatalf("rejected Put was not followed by absence: present=%t, err=%v", present, err)
	}
	history = append(history, historyOperation{start: 3, end: 4, read: true})
	before := s.faults.putCalls.Load()
	unknown := historyOperation{start: 5, end: 6, value: registerValue{"late", true}}
	callCtx, stopCall := context.WithTimeout(ctx, time.Second)
	defer stopCall()
	outcome := make(chan error, 1)
	go func() { outcome <- client.Put(callCtx, key.Space, key.Bytes, []byte(unknown.value.bytes)) }()
	select {
	case <-entered:
	case <-callCtx.Done():
		t.Fatal("Put did not reach the fixture before its deadline")
	}
	err = <-outcome
	if !errors.As(err, &failure) || !failure.Unknown || connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("attempted Put did not return unknown at deadline: %v", err)
	}
	history = recordMutation(t, history, unknown, err)
	for _, n := range s.nodes {
		if state, err := n.db.Sample(ctx, key); err != nil || state.Tag != 0 {
			t.Fatalf("delayed Put was dispatched early: %+v, %v", state, err)
		}
	}
	close(release)
	select {
	case status := <-handled:
		if status != http.StatusOK {
			t.Fatalf("delayed dispatch returned HTTP %d", status)
		}
	case <-ctx.Done():
		t.Fatal("delayed dispatch did not finish")
	}
	got, present, err := s.clients[1].Read(ctx, key.Space, key.Bytes)
	if err != nil || !present || string(got) != unknown.value.bytes {
		t.Fatalf("later read did not see the unknown mutation: %q, %t, %v", got, present, err)
	}
	history = append(history, historyOperation{start: 7, end: 8, read: true, value: registerValue{string(got), present}})
	if len(history) != 3 || history[1].end != 0 || !hasLegalOrder(history) ||
		hasLegalOrder([]historyOperation{history[0], history[2]}) ||
		hasLegalOrder(append([]historyOperation{rejected}, history...)) {
		t.Fatalf("wrong history treatment of rejection or pending publication: %+v", history)
	}
	if calls := s.faults.putCalls.Load() - before; calls != 1 {
		t.Fatalf("one attempted Put yielded %d transport calls", calls)
	}
}

func TestSDKEndpointPolicy(t *testing.T) {
	var readCalls, deleteCalls [3]atomic.Uint32
	var redirect atomic.Bool
	var redirected atomic.Uint32
	s := startTestStoresWith(t, 0, func(i int, next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case knotv1connect.StoreServiceReadProcedure:
				readCalls[i].Add(1)
				if i == 0 && redirect.Load() {
					http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
					return
				}
				if i == 0 || i == 2 {
					status := http.StatusServiceUnavailable
					if i == 2 {
						status = http.StatusForbidden
					}
					http.Error(w, "read fixture", status)
					return
				}
			case knotv1connect.StoreServiceDeleteProcedure:
				deleteCalls[i].Add(1)
				http.Error(w, "response without a known outcome", http.StatusServiceUnavailable)
				return
			case "/redirected":
				redirected.Add(1)
			}
			next.ServeHTTP(w, r)
		})
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := testClient(t, s.identity, s.endpoints...)
	for range 2 {
		if _, present, err := client.Read(ctx, "rotation", nil); err != nil || present {
			t.Fatalf("read failover or rotation failed: present=%t, %v", present, err)
		}
	}
	if _, _, err := client.Read(ctx, "rotation", nil); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("non-unavailable read was retried: %v", err)
	}
	if a, b, c := readCalls[0].Load(), readCalls[1].Load(), readCalls[2].Load(); a != 1 || b != 2 || c != 1 {
		t.Fatalf("wrong endpoint counts after read rotation: [%d %d %d]", a, b, c)
	}
	var failure *sdk.MutationError
	if err := client.Delete(ctx, "rotation", nil); !errors.As(err, &failure) || !failure.Unknown ||
		deleteCalls[0].Load() != 1 || deleteCalls[1].Load() != 0 || deleteCalls[2].Load() != 0 {
		t.Fatalf("attempted Delete did not stop at one unknown result: %v", err)
	}
	redirect.Store(true)
	client = testClient(t, s.identity, s.endpoints[0])
	if _, _, err := client.Read(ctx, "redirect", nil); err == nil || redirected.Load() != 0 {
		t.Fatalf("SDK followed an HTTP redirect: %v", err)
	}
	cfg := testTLS(t, s.identity)
	dns := "https://STORE.ns.svc.cluster.local:443/"
	if c, err := sdk.New([]string{dns}, cfg); err != nil {
		t.Fatalf("single Service DNS authority was rejected: %v", err)
	} else {
		c.CloseIdleConnections()
	}
	if _, err := sdk.New([]string{dns, "https://store.ns.svc.cluster.local"}, cfg); err == nil {
		t.Fatal("equivalent endpoint authorities were not rejected")
	}
}
