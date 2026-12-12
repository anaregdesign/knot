package rpc

import (
	"testing"

	peerv1 "github.com/anaregdesign/knot/pb/knot/peer/v1"
	"github.com/anaregdesign/knot/store/internal/core"
)

func TestReceiptCannotVoteInAnotherSlot(t *testing.T) {
	client := &PeerClient{sender: 0, replica: 2}
	op := core.Operation{1}
	for _, test := range []struct {
		name    string
		receipt *peerv1.Receipt
		valid   bool
	}{
		{"bound", &peerv1.Receipt{Token: client.token(op), ReplicaId: 2}, true},
		{"other slot", &peerv1.Receipt{Token: client.token(op), ReplicaId: 1}, false},
		{"other invocation", &peerv1.Receipt{Token: client.token(core.Operation{2}), ReplicaId: 2}, false},
		{"missing token", &peerv1.Receipt{ReplicaId: 2}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := client.verify(test.receipt, op); (err == nil) != test.valid {
				t.Fatalf("received %v, expected valid=%v", err, test.valid)
			}
		})
	}
}
