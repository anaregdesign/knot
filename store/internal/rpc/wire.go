package rpc

import (
	"context"
	"errors"
	"fmt"

	"connectrpc.com/connect"
	peerv1 "github.com/anaregdesign/knot/pb/knot/peer/v1"
	knotv1 "github.com/anaregdesign/knot/pb/knot/v1"
	"github.com/anaregdesign/knot/store/internal/core"
)

func options() []connect.HandlerOption {
	return []connect.HandlerOption{connect.WithReadMaxBytes(core.MaxMessage), connect.WithSendMaxBytes(core.MaxMessage)}
}

func decodeKey(key *knotv1.Key) (core.Key, error) {
	k := core.Key{Space: key.GetKeyspace(), Bytes: key.GetKey()}
	return k, k.Validate()
}

func encodeKey(key core.Key) *knotv1.Key {
	return &knotv1.Key{Keyspace: key.Space, Key: key.Bytes}
}

func encodeEntry(entry core.Entry) *peerv1.Entry {
	e := &peerv1.Entry{Tag: entry.Tag}
	if entry.Present {
		e.State = &peerv1.Entry_Value{Value: entry.Value}
	} else {
		e.State = &peerv1.Entry_Tombstone{Tombstone: &knotv1.Absent{}}
	}
	return e
}

func decodeEntry(wire *peerv1.Entry, allowInitial bool) (core.Entry, error) {
	e := core.Entry{Tag: wire.GetTag()}
	switch state := wire.GetState().(type) {
	case *peerv1.Entry_Value:
		e.Present, e.Value = true, state.Value
	case *peerv1.Entry_Tombstone:
		if state.Tombstone == nil {
			return core.Entry{}, fmt.Errorf("%w: missing tombstone", core.ErrInvalid)
		}
	default:
		return core.Entry{}, fmt.Errorf("%w: missing entry state", core.ErrInvalid)
	}
	return e, e.Validate(allowInitial)
}

func rpcError(err error) *connect.Error {
	switch {
	case errors.Is(err, core.ErrCapacity):
		return connect.NewError(connect.CodeResourceExhausted, errors.New("Knot size or tag limit exceeded"))
	case errors.Is(err, core.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, errors.New("invalid Knot request"))
	case errors.Is(err, core.ErrUnavailable):
		return connect.NewError(connect.CodeUnavailable, errors.New("quorum or local durable storage unavailable"))
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("operation deadline exceeded"))
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, errors.New("operation canceled"))
	default:
		return connect.NewError(connect.CodeInternal, errors.New("Knot operation failed"))
	}
}
