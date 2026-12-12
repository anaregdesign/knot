// Package sdk provides the Knot v0 client over ConnectRPC and mutual TLS.
package sdk

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"

	"connectrpc.com/connect"
	"github.com/anaregdesign/knot/pb/contract"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/pb/knot/v1/knotv1connect"
	"github.com/anaregdesign/knot/pb/transport"
)

type Client struct {
	http    *http.Client
	stores  []knotv1connect.StoreServiceClient
	counter atomic.Uint64
}

// LoadTLS loads the cluster CA and the SDK client's own certificate and key.
func LoadTLS(caFile, certFile, keyFile string) (*tls.Config, error) {
	return transport.LoadTLS(caFile, certFile, keyFile)
}

// New accepts one or more HTTPS endpoints, including a Kubernetes Service DNS.
// Calls use the caller's context. A Client is safe for concurrent use.
func New(endpoints []string, tlsConfig *tls.Config) (*Client, error) {
	if len(endpoints) == 0 || tlsConfig == nil || tlsConfig.InsecureSkipVerify ||
		tlsConfig.ServerName != "" || tlsConfig.RootCAs == nil || len(tlsConfig.Certificates) != 1 {
		return nil, errors.New("Knot requires HTTPS endpoints, a cluster CA, and one client identity with hostname verification")
	}
	cfg := tlsConfig.Clone()
	cfg.MinVersion = tls.VersionTLS13
	client := &Client{http: transport.HTTPClient(cfg)}
	seen := make(map[string]bool, len(endpoints))
	for _, raw := range endpoints {
		endpoint, err := transport.Endpoint(raw)
		if err != nil {
			return nil, err
		}
		if seen[endpoint] {
			return nil, errors.New("duplicate Knot endpoint")
		}
		seen[endpoint] = true
		client.stores = append(client.stores, knotv1connect.NewStoreServiceClient(client.http, endpoint,
			connect.WithReadMaxBytes(contract.MaxMessage), connect.WithSendMaxBytes(contract.MaxMessage)))
	}
	return client, nil
}

// CloseIdleConnections releases idle connections without interrupting calls.
func (c *Client) CloseIdleConnections() { c.http.CloseIdleConnections() }

func (c *Client) next() int {
	return int((c.counter.Add(1) - 1) % uint64(len(c.stores)))
}

// Read distinguishes a present empty value from absence. It may try another
// endpoint for an unavailable read, within the caller's context.
func (c *Client) Read(ctx context.Context, keyspace string, key []byte) (value []byte, present bool, err error) {
	if err := contract.CheckKey(keyspace, key); err != nil {
		return nil, false, err
	}
	start := c.next()
	for i := range c.stores {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		store := c.stores[(start+i)%len(c.stores)]
		res, callErr := store.Read(ctx, connect.NewRequest(&knotv1.ReadRequest{
			Key: &knotv1.Key{Keyspace: keyspace, Key: key},
		}))
		if callErr != nil {
			if connect.CodeOf(callErr) != connect.CodeUnavailable {
				return nil, false, callErr
			}
			err = callErr
			continue
		}
		switch result := res.Msg.GetResult().(type) {
		case *knotv1.ReadResponse_Value:
			if err := contract.CheckValue(result.Value); err != nil {
				return nil, false, fmt.Errorf("invalid Knot read response: %w", err)
			}
			return result.Value, true, nil
		case *knotv1.ReadResponse_Absent:
			if result.Absent != nil {
				return nil, false, nil
			}
		}
		return nil, false, errors.New("Knot read response has no valid result")
	}
	return nil, false, err
}

// MutationError reports whether a failed mutation may already have taken effect.
type MutationError struct {
	Cause   error
	Unknown bool
}

func (e *MutationError) Error() string {
	outcome := "rejected"
	if e.Unknown {
		outcome = "outcome unknown"
	}
	return fmt.Sprintf("Knot mutation %s: %v", outcome, e.Cause)
}

func (e *MutationError) Unwrap() error { return e.Cause }

func mutationFailure(err error) error {
	if err == nil {
		return nil
	}
	const rejected = knotv1.MutationOutcome_MUTATION_OUTCOME_REJECTED
	unknown := true
	var rpcErr *connect.Error
	if errors.As(err, &rpcErr) && connect.IsWireError(rpcErr) {
		outcomes := 0
		for _, detail := range rpcErr.Details() {
			if detail.Type() != "knot.v1.MutationFailure" {
				continue
			}
			outcomes++
			msg, decodeErr := detail.Value()
			failure, ok := msg.(*knotv1.MutationFailure)
			unknown = decodeErr != nil || !ok || failure.GetOutcome() != rejected
		}
		unknown = unknown || outcomes != 1
	}
	return &MutationError{Cause: err, Unknown: unknown}
}

// Put attempts exactly one RPC and never retries an unknown mutation outcome.
func (c *Client) Put(ctx context.Context, keyspace string, key, value []byte) error {
	if err := ctx.Err(); err != nil {
		return &MutationError{Cause: err}
	}
	if err := contract.CheckKey(keyspace, key); err != nil {
		return &MutationError{Cause: err}
	}
	if err := contract.CheckValue(value); err != nil {
		return &MutationError{Cause: err}
	}
	_, err := c.stores[c.next()].Put(ctx, connect.NewRequest(&knotv1.PutRequest{
		Key: &knotv1.Key{Keyspace: keyspace, Key: key}, Value: value,
	}))
	return mutationFailure(err)
}

// Delete attempts exactly one RPC, including when the key is absent.
func (c *Client) Delete(ctx context.Context, keyspace string, key []byte) error {
	if err := ctx.Err(); err != nil {
		return &MutationError{Cause: err}
	}
	if err := contract.CheckKey(keyspace, key); err != nil {
		return &MutationError{Cause: err}
	}
	_, err := c.stores[c.next()].Delete(ctx, connect.NewRequest(&knotv1.DeleteRequest{
		Key: &knotv1.Key{Keyspace: keyspace, Key: key},
	}))
	return mutationFailure(err)
}
