package rpc

import (
	"errors"
	"testing"
	"time"
)

func TestFailedPeerCanProbeAgain(t *testing.T) {
	b := breaker{cooldown: time.Second}
	now := time.Unix(1, 0)
	probe, ok := b.start(now)
	if probe || !ok {
		t.Fatal("new breaker is not closed")
	}
	b.finish(false, now, errors.New("peer unavailable"), false)
	if _, ok := b.start(now); ok {
		t.Fatal("accepted a contact in cooldown")
	}
	later := now.Add(time.Second)
	if probe, ok := b.start(later); !probe || !ok {
		t.Fatal("cooldown prevented a recovery probe")
	}
	if _, ok := b.start(later); ok {
		t.Fatal("admitted a second probe")
	}
	b.finish(true, later, nil, false)
	if probe, ok := b.start(later); probe || !ok {
		t.Fatal("successful probe did not close breaker")
	}
}
