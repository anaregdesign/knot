package rpc

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/pb/knot/v1/knotv1connect"
	"github.com/anaregdesign/knot/store/internal/core"
)

type StoreHandler struct {
	Cluster     string
	Coordinator *core.Coordinator
	Log         *slog.Logger
}

func (h StoreHandler) Handler() (string, http.Handler) {
	return knotv1connect.NewStoreServiceHandler(h, options()...)
}

func (h StoreHandler) Read(ctx context.Context, req *connect.Request[knotv1.ReadRequest]) (*connect.Response[knotv1.ReadResponse], error) {
	if !IsPublicClient(ctx, h.Cluster) {
		return nil, publicDenied()
	}
	key, err := decodeKey(req.Msg.GetKey())
	if err != nil {
		return nil, rpcError(err)
	}
	entry, err := h.Coordinator.Read(ctx, key)
	if err != nil {
		h.Log.Warn("read failed", "error", err)
		return nil, rpcError(err)
	}
	out := &knotv1.ReadResponse{Result: &knotv1.ReadResponse_Absent{Absent: &knotv1.Absent{}}}
	if entry.Present {
		out.Result = &knotv1.ReadResponse_Value{Value: entry.Value}
	}
	return connect.NewResponse(out), nil
}

func publicDenied() *connect.Error {
	return connect.NewError(connect.CodePermissionDenied, errors.New("public client role required"))
}

func mutationDetail(err *connect.Error, outcome knotv1.MutationOutcome, log *slog.Logger) *connect.Error {
	detail, detailErr := connect.NewErrorDetail(&knotv1.MutationFailure{Outcome: outcome})
	if detailErr != nil {
		log.Error("encode mutation outcome", "error", detailErr)
		return err
	}
	err.AddDetail(detail)
	return err
}

func (h StoreHandler) mutate(ctx context.Context, wire *knotv1.Key, value []byte, present bool) error {
	const rejected = knotv1.MutationOutcome_MUTATION_OUTCOME_REJECTED
	if !IsPublicClient(ctx, h.Cluster) {
		return mutationDetail(publicDenied(), rejected, h.Log)
	}
	key, err := decodeKey(wire)
	if err != nil {
		return mutationDetail(rpcError(err), rejected, h.Log)
	}
	if err := h.Coordinator.Mutate(ctx, key, value, present); err != nil {
		outcome := rejected
		var failure *core.MutationError
		if !errors.As(err, &failure) || failure.Unknown {
			outcome = knotv1.MutationOutcome_MUTATION_OUTCOME_UNKNOWN
		}
		h.Log.Warn("mutation failed", "outcome", outcome, "error", err)
		return mutationDetail(rpcError(err), outcome, h.Log)
	}
	return nil
}

func (h StoreHandler) Put(ctx context.Context, req *connect.Request[knotv1.PutRequest]) (*connect.Response[knotv1.PutResponse], error) {
	if err := h.mutate(ctx, req.Msg.GetKey(), req.Msg.GetValue(), true); err != nil {
		return nil, err
	}
	return connect.NewResponse(&knotv1.PutResponse{}), nil
}

func (h StoreHandler) Delete(ctx context.Context, req *connect.Request[knotv1.DeleteRequest]) (*connect.Response[knotv1.DeleteResponse], error) {
	if err := h.mutate(ctx, req.Msg.GetKey(), nil, false); err != nil {
		return nil, err
	}
	return connect.NewResponse(&knotv1.DeleteResponse{}), nil
}
