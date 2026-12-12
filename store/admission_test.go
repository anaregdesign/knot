package store

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/anaregdesign/knot/pb/contract"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/pb/knot/v1/knotv1connect"
	"github.com/anaregdesign/knot/pb/transport"
	"github.com/anaregdesign/knot/sdk"
	"github.com/anaregdesign/knot/store/internal/core"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestExactKeyspacesAndEmptyState(t *testing.T) {
	s := startTestStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const composed, decomposed = "caf\u00e9", "cafe\u0301"
	key := []byte{0, 0xff, 0}
	read := func(client *sdk.Client, space string, k, want []byte, present bool) {
		t.Helper()
		if got, found, err := client.Read(ctx, space, k); err != nil || found != present || !bytes.Equal(got, want) {
			t.Fatalf("read (%q, %x) = (%x, %t, %v); want (%x, %t)", space, k, got, found, err, want, present)
		}
	}
	if err := s.clients[0].Put(ctx, composed, key, nil); err != nil {
		t.Fatal(err)
	}
	read(s.clients[1], decomposed, key, nil, false)
	if err := s.clients[2].Put(ctx, decomposed, key, []byte{0xff}); err != nil {
		t.Fatal(err)
	}
	read(s.clients[1], composed, key, nil, true)
	read(s.clients[0], decomposed, key, []byte{0xff}, true)

	emptyKey := core.Key{Space: composed}
	read(s.clients[1], composed, nil, nil, false)
	var prior uint64
	for range 2 {
		if err := s.clients[0].Delete(ctx, composed, nil); err != nil {
			t.Fatal(err)
		}
		var tombstone core.Entry
		await(t, "a newer durable tombstone for Delete of the absent empty key", func() bool {
			entry, err := s.nodes[2].db.Sample(ctx, emptyKey)
			tombstone = entry
			return err == nil && !entry.Present && entry.Tag > prior
		})
		prior = tombstone.Tag
	}
	read(s.clients[2], composed, nil, nil, false)
	read(s.clients[2], composed, key, nil, true)
}

func TestSDKAndStoreInputLimits(t *testing.T) {
	s := startTestStores(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	space := strings.Repeat("\u00e9", 127) + "k"
	key := bytes.Repeat([]byte{0xff}, contract.MaxKey)
	value := bytes.Repeat([]byte{0xd3}, contract.MaxValue)
	if err := s.clients[0].Put(ctx, space, key, value); err != nil {
		t.Fatal(err)
	}
	if got, present, err := s.clients[2].Read(ctx, space, key); err != nil || !present || !bytes.Equal(got, value) {
		t.Fatalf("read at logical limits: size=%d, present=%t, err=%v", len(got), present, err)
	}
	httpClient := transport.HTTPClient(testTLS(t, s.identity))
	t.Cleanup(httpClient.CloseIdleConnections)
	wire := knotv1connect.NewStoreServiceClient(httpClient, s.endpoints[0])
	for _, tt := range []struct {
		name, space string
		key, value  []byte
		want        error
		code        connect.Code
	}{
		{"empty-keyspace", "", nil, nil, contract.ErrInvalid, connect.CodeInvalidArgument},
		{"invalid-utf8", "\xff", nil, nil, contract.ErrInvalid, connect.CodeInvalidArgument},
		{"keyspace-plus-one", space + "k", nil, nil, contract.ErrCapacity, connect.CodeResourceExhausted},
		{"key-plus-one", space, make([]byte, len(key)+1), nil, contract.ErrCapacity, connect.CodeResourceExhausted},
		{"value-plus-one", space, key, make([]byte, len(value)+1), contract.ErrCapacity, connect.CodeResourceExhausted},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := s.faults.putCalls.Load()
			err := s.clients[0].Put(ctx, tt.space, tt.key, tt.value)
			var failure *sdk.MutationError
			if !errors.As(err, &failure) || failure.Unknown || !errors.Is(err, tt.want) || s.faults.putCalls.Load() != before {
				t.Fatalf("SDK admission did not reject locally: %v", err)
			}
			if tt.name == "invalid-utf8" {
				// The typed Go encoder refuses this string. Encode only the invalid
				// field here so the Store's Protobuf decoder is exercised instead.
				rawKey := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), tt.space)
				rawRead := protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), rawKey)
				req, err := http.NewRequestWithContext(ctx, http.MethodPost,
					s.endpoints[0]+knotv1connect.StoreServiceReadProcedure, bytes.NewReader(rawRead))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/proto")
				req.Header.Set("Connect-Protocol-Version", "1")
				res, err := httpClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = res.Body.Close() }()
				if res.StatusCode != http.StatusBadRequest {
					t.Fatalf("invalid UTF-8 reached a successful read: HTTP %d", res.StatusCode)
				}
				return
			}
			_, err = wire.Put(ctx, connect.NewRequest(&knotv1.PutRequest{
				Key: &knotv1.Key{Keyspace: tt.space, Key: tt.key}, Value: tt.value,
			}))
			if connect.CodeOf(err) != tt.code {
				t.Fatalf("wire admission: got %v, want %v", err, tt.code)
			}
		})
	}
	if _, err := wire.Read(ctx, connect.NewRequest(&knotv1.ReadRequest{})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unset wire key: %v", err)
	}
}

func padAdmissionMessage(t *testing.T, msg proto.Message, extra int) {
	t.Helper()
	const field protowire.Number = 100
	length := contract.MaxMessage - proto.Size(msg) - protowire.SizeTag(field) - 3 + extra
	msg.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, field, protowire.BytesType), make([]byte, length)))
	if got := proto.Size(msg); got != contract.MaxMessage+extra {
		t.Fatalf("encoded fixture size %d, want %d", got, contract.MaxMessage+extra)
	}
}

func TestCompleteRequestBoundary(t *testing.T) {
	s := startTestStores(t)
	client := transport.HTTPClient(testTLS(t, s.identity))
	t.Cleanup(client.CloseIdleConnections)
	wire := knotv1connect.NewStoreServiceClient(client, s.endpoints[0])
	for _, extra := range []int{0, 1} {
		req := &knotv1.ReadRequest{Key: &knotv1.Key{Keyspace: "wire-size"}}
		padAdmissionMessage(t, req, extra)
		res, err := wire.Read(t.Context(), connect.NewRequest(req))
		if extra == 0 && (err != nil || res.Msg.GetAbsent() == nil) ||
			extra == 1 && connect.CodeOf(err) != connect.CodeResourceExhausted {
			t.Fatalf("encoded request %d beyond cap: %v, %v", extra, res, err)
		}
	}
}

type admissionReadServer struct {
	knotv1connect.UnimplementedStoreServiceHandler
	results map[string]*knotv1.ReadResponse
}

func (s admissionReadServer) Read(_ context.Context, req *connect.Request[knotv1.ReadRequest]) (*connect.Response[knotv1.ReadResponse], error) {
	msg := s.results[req.Msg.GetKey().GetKeyspace()]
	if msg == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unknown admission fixture case"))
	}
	return connect.NewResponse(msg), nil
}

func TestSDKReadAdmission(t *testing.T) {
	pki := newTestPKI(t)
	cfg := testTLS(t, pki.issue(t, "replica/0"))
	present := func(value []byte) *knotv1.ReadResponse {
		return &knotv1.ReadResponse{Result: &knotv1.ReadResponse_Value{Value: value}}
	}
	results := map[string]*knotv1.ReadResponse{
		"absent":          {Result: &knotv1.ReadResponse_Absent{Absent: &knotv1.Absent{}}},
		"unset":           {},
		"cap":             present(nil),
		"wire-plus-one":   present(nil),
		"max-value":       present(make([]byte, contract.MaxValue)),
		"oversized-value": present(make([]byte, contract.MaxValue+1)),
	}
	padAdmissionMessage(t, results["cap"], 0)
	padAdmissionMessage(t, results["wire-plus-one"], 1)
	_, handler := knotv1connect.NewStoreServiceHandler(admissionReadServer{results: results})
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, Certificates: cfg.Certificates,
		ClientCAs: cfg.RootCAs, ClientAuth: tls.RequireAndVerifyClientCert}
	server.StartTLS()
	t.Cleanup(server.Close)
	client := testClient(t, pki.issue(t, "client/admission"), server.URL)

	for _, tt := range []struct {
		space   string
		length  int
		present bool
	}{
		{"absent", 0, false}, {"cap", 0, true}, {"max-value", contract.MaxValue, true},
	} {
		if got, found, err := client.Read(t.Context(), tt.space, nil); err != nil || len(got) != tt.length || found != tt.present {
			t.Fatalf("%s: size=%d, present=%t, err=%v", tt.space, len(got), found, err)
		}
	}
	t.Run("oversized-value", func(t *testing.T) {
		if v, present, err := client.Read(t.Context(), "oversized-value", nil); !errors.Is(err, contract.ErrCapacity) || v != nil || present {
			t.Fatalf("oversized decoded value: size=%d, present=%t, err=%v", len(v), present, err)
		}
	})
	if v, present, err := client.Read(t.Context(), "unset", nil); err == nil || v != nil || present {
		t.Fatalf("unset wire state: size=%d, present=%t, err=%v", len(v), present, err)
	}
	if _, present, err := client.Read(t.Context(), "wire-plus-one", nil); connect.CodeOf(err) != connect.CodeResourceExhausted || present {
		t.Fatalf("oversized wire response: present=%t, err=%v", present, err)
	}
}
