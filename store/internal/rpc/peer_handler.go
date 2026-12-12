package rpc

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"
	peerv1 "github.com/anaregdesign/knot/pb/knot/peer/v1"
	"github.com/anaregdesign/knot/pb/knot/peer/v1/peerv1connect"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/store/internal/core"
)

type PeerHandler struct {
	Cluster string
	Self    uint32
	Members int
	Local   core.Local
	Log     *slog.Logger
}

func (h PeerHandler) Handler() (string, http.Handler) {
	return peerv1connect.NewPeerServiceHandler(h, options()...)
}

func (h PeerHandler) authorize(ctx context.Context, token *peerv1.Token) error {
	if token == nil || len(token.GetOperationId()) != len(core.Operation{}) {
		return rpcError(core.ErrInvalid)
	}
	if token.GetSenderId() >= uint32(h.Members) || !isPeer(ctx, h.Cluster, token.GetSenderId()) {
		return connect.NewError(connect.CodePermissionDenied, errors.New("configured peer identity required"))
	}
	return nil
}

func (h PeerHandler) receipt(token *peerv1.Token) *peerv1.Receipt {
	return &peerv1.Receipt{Token: token, ReplicaId: h.Self}
}

func (h PeerHandler) Query(ctx context.Context, req *connect.Request[peerv1.QueryRequest]) (*connect.Response[peerv1.QueryResponse], error) {
	if err := h.authorize(ctx, req.Msg.GetToken()); err != nil {
		return nil, err
	}
	key, err := decodeKey(req.Msg.GetKey())
	if err != nil {
		return nil, rpcError(err)
	}
	entry, err := h.Local.Sample(ctx, key)
	if err != nil {
		h.Log.Warn("peer sample failed", "error", err)
		return nil, rpcError(err)
	}
	return connect.NewResponse(&peerv1.QueryResponse{Receipt: h.receipt(req.Msg.GetToken()), Entry: encodeEntry(entry)}), nil
}

func (h PeerHandler) Apply(ctx context.Context, req *connect.Request[peerv1.ApplyRequest]) (*connect.Response[peerv1.ApplyResponse], error) {
	tag, err := h.install(ctx, req.Msg.GetToken(), req.Msg.GetKey(), req.Msg.GetEntry())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&peerv1.ApplyResponse{Receipt: h.receipt(req.Msg.GetToken()), DurableTag: tag}), nil
}

func (h PeerHandler) Repair(ctx context.Context, req *connect.Request[peerv1.RepairRequest]) (*connect.Response[peerv1.RepairResponse], error) {
	tag, err := h.install(ctx, req.Msg.GetToken(), req.Msg.GetKey(), req.Msg.GetEntry())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&peerv1.RepairResponse{Receipt: h.receipt(req.Msg.GetToken()), DurableTag: tag}), nil
}

func (h PeerHandler) install(ctx context.Context, token *peerv1.Token, wireKey *knotv1.Key, wireEntry *peerv1.Entry) (uint64, error) {
	if err := h.authorize(ctx, token); err != nil {
		return 0, err
	}
	key, err := decodeKey(wireKey)
	if err != nil {
		return 0, rpcError(err)
	}
	entry, err := decodeEntry(wireEntry, false)
	if err != nil {
		return 0, rpcError(err)
	}
	floor, err := h.Local.Apply(ctx, key, entry)
	if err != nil {
		h.Log.Warn("peer install failed", "error", err)
		return 0, rpcError(err)
	}
	return floor, nil
}
