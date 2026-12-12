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

func TestMutationFailureRequiresUnambiguousWireRejection(t *testing.T) {
	rejected, err := connect.NewErrorDetail(&knotv1.MutationFailure{
		Outcome: knotv1.MutationOutcome_MUTATION_OUTCOME_REJECTED,
	})
	if err != nil {
		t.Fatal(err)
	}
	unset, err := connect.NewErrorDetail(&knotv1.MutationFailure{})
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := connect.NewErrorDetail(&knotv1.Absent{})
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("fixture")
	for _, tt := range []struct {
		name    string
		wire    bool
		details []*connect.ErrorDetail
		unknown bool
	}{
		{"one-rejection", true, []*connect.ErrorDetail{unrelated, rejected}, false},
		{"no-outcome", true, []*connect.ErrorDetail{unrelated}, true},
		{"ambiguous-rejection", true, []*connect.ErrorDetail{rejected, rejected}, true},
		{"invalid-second-outcome", true, []*connect.ErrorDetail{rejected, unset}, true},
		{"not-a-wire-error", false, []*connect.ErrorDetail{rejected}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rpcErr := connect.NewError(connect.CodeUnavailable, cause)
			if tt.wire {
				rpcErr = connect.NewWireError(connect.CodeUnavailable, cause)
			}
			for _, detail := range tt.details {
				rpcErr.AddDetail(detail)
			}
			var failure *MutationError
			if got := mutationFailure(rpcErr); !errors.As(got, &failure) || failure.Unknown != tt.unknown || !errors.Is(got, cause) {
				t.Fatalf("unexpected outcome: %v", got)
			}
		})
	}
}
