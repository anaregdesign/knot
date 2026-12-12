package rpc

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net/http"

	"connectrpc.com/connect"
	"github.com/anaregdesign/knot/internal/transport"
	peerv1 "github.com/anaregdesign/knot/pb/knot/peer/v1"
	"github.com/anaregdesign/knot/pb/knot/peer/v1/peerv1connect"
	"github.com/anaregdesign/knot/store/internal/core"
)

type PeerClient struct {
	http    *http.Client
	peer    peerv1connect.PeerServiceClient
	sender  uint32
	replica uint32
}

func NewPeer(base *tls.Config, cluster, endpoint string, sender, replica uint32) *PeerClient {
	client := transport.HTTPClient(peerTLS(base, cluster, replica))
	return &PeerClient{http: client, peer: peerv1connect.NewPeerServiceClient(client, endpoint,
		connect.WithReadMaxBytes(core.MaxMessage), connect.WithSendMaxBytes(core.MaxMessage)), sender: sender, replica: replica}
}

func (p *PeerClient) Close() { p.http.CloseIdleConnections() }

func (p *PeerClient) token(id core.Operation) *peerv1.Token {
	return &peerv1.Token{OperationId: id[:], SenderId: p.sender}
}

func (p *PeerClient) verify(receipt *peerv1.Receipt, id core.Operation) error {
	token := receipt.GetToken()
	if token == nil || receipt.GetReplicaId() != p.replica || token.GetSenderId() != p.sender ||
		!bytes.Equal(token.GetOperationId(), id[:]) {
		return errors.New("peer receipt does not match replica and operation")
	}
	return nil
}

func (p *PeerClient) Query(ctx context.Context, id core.Operation, key core.Key) (core.Entry, error) {
	res, err := p.peer.Query(ctx, connect.NewRequest(&peerv1.QueryRequest{Token: p.token(id), Key: encodeKey(key)}))
	if err != nil {
		return core.Entry{}, err
	}
	if err := p.verify(res.Msg.GetReceipt(), id); err != nil {
		return core.Entry{}, err
	}
	return decodeEntry(res.Msg.GetEntry(), true)
}

func (p *PeerClient) Apply(ctx context.Context, id core.Operation, key core.Key, entry core.Entry) (uint64, error) {
	res, err := p.peer.Apply(ctx, connect.NewRequest(&peerv1.ApplyRequest{
		Token: p.token(id), Key: encodeKey(key), Entry: encodeEntry(entry),
	}))
	if err != nil {
		return 0, err
	}
	if err := p.verify(res.Msg.GetReceipt(), id); err != nil {
		return 0, err
	}
	return res.Msg.GetDurableTag(), nil
}
