package sdk

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/anaregdesign/knot/pb/contract"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/pb/knot/v1/knotv1connect"
)

type admissionReadClient struct {
	knotv1connect.StoreServiceClient
	value []byte
}

func (c admissionReadClient) Read(context.Context, *connect.Request[knotv1.ReadRequest]) (*connect.Response[knotv1.ReadResponse], error) {
	return connect.NewResponse(&knotv1.ReadResponse{Result: &knotv1.ReadResponse_Value{Value: c.value}}), nil
}

func TestReadRejectsOversizedDecodedValue(t *testing.T) {
	client := &Client{stores: []knotv1connect.StoreServiceClient{admissionReadClient{value: make([]byte, contract.MaxValue+1)}}}
	if value, present, err := client.Read(t.Context(), "admission", nil); !errors.Is(err, contract.ErrCapacity) || value != nil || present {
		t.Fatalf("oversized decoded value: size=%d, present=%t, err=%v", len(value), present, err)
	}
}
