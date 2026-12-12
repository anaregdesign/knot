package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	peerv1 "github.com/anaregdesign/knot/pb/knot/peer/v1"
	"github.com/anaregdesign/knot/pb/knot/peer/v1/peerv1connect"
	"github.com/anaregdesign/knot/store/internal/core"
	"google.golang.org/protobuf/proto"
)

func TestRepairCapturedPage(t *testing.T) {
	for _, mode := range []string{"quarantine", "restart"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			held, release := make(chan struct{}), make(chan struct{})
			type offer struct {
				replica int
				key     string
				tag     uint64
				present bool
			}
			var mu sync.Mutex
			var seen []offer
			s := startTestStoresWith(t, time.Hour, func(i int, next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == peerv1connect.PeerServiceRepairProcedure {
						body, err := io.ReadAll(r.Body)
						if err != nil {
							http.Error(w, err.Error(), http.StatusBadRequest)
							return
						}
						var msg peerv1.RepairRequest
						if err := proto.Unmarshal(body, &msg); err != nil {
							http.Error(w, err.Error(), http.StatusBadRequest)
							return
						}
						entry := msg.GetEntry()
						mu.Lock()
						seen = append(seen, offer{i, string(msg.GetKey().GetKey()), entry.GetTag(), entry.GetTombstone() == nil})
						first := len(seen) == 1
						mu.Unlock()
						if first {
							close(held)
							select {
							case <-release:
							case <-r.Context().Done():
								return
							}
						}
						r.Body = io.NopCloser(bytes.NewReader(body))
					}
					next.ServeHTTP(w, r)
				})
			})
			source := s.nodes[0]
			keys := []core.Key{{Space: "page", Bytes: []byte("a")}, {Space: "page", Bytes: []byte("a\x00")}}
			old, deleted := make([]core.Entry, len(keys)), make([]core.Entry, len(keys))
			reserve := func(n *node, k core.Key, observed uint64) uint64 {
				t.Helper()
				tag, err := n.db.Reserve(ctx, k, observed)
				if err != nil {
					t.Fatal(err)
				}
				return tag
			}
			install := func(n *node, k core.Key, e core.Entry) {
				t.Helper()
				if tag, err := n.db.Apply(ctx, k, e); err != nil || tag != e.Tag {
					t.Fatalf("seed replica %d: floor=%d, err=%v", n.config.Member, tag, err)
				}
			}
			reserved := reserve(s.nodes[2], keys[0], 0)
			for i, k := range keys {
				old[i] = core.Entry{Tag: reserve(source, k, 0), Present: true, Value: []byte("old")}
				install(source, k, old[i])
			}
			sweepCtx, stopSweep := context.WithCancel(ctx)
			defer stopSweep()
			done := make(chan struct{})
			go func() { source.repairPage(sweepCtx, nil); close(done) }()
			select {
			case <-held:
			case <-ctx.Done():
				t.Fatal("repair did not offer the captured page")
			}
			for i, k := range keys {
				deleted[i] = core.Entry{Tag: reserve(source, k, old[i].Tag)}
				for _, n := range s.nodes {
					install(n, k, deleted[i])
				}
			}
			want := old
			switch mode {
			case "quarantine":
				if _, err := source.db.Apply(ctx, keys[0], core.Entry{Tag: deleted[0].Tag, Present: true}); !errors.Is(err, core.ErrConflict) {
					t.Fatalf("failed to quarantine source: %v", err)
				}
				if _, _, err := source.db.Page(ctx, nil, 2); !errors.Is(err, core.ErrUnavailable) {
					t.Fatalf("source captured a fresh page after quarantine: %v", err)
				}
				close(release)
				<-done
			case "restart":
				stopSweep()
				<-done
				s.stop[0]()
				mu.Lock()
				canceledAt := len(seen)
				mu.Unlock()
				if canceledAt != 1 {
					t.Fatalf("stopped sweep sent %d offers; want only the held first request", canceledAt)
				}
				cfg := source.config
				cfg.Bootstrap = false
				reopened, err := openNode(ctx, cfg, slog.New(slog.DiscardHandler))
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := reopened.close(); err != nil {
						t.Error(err)
					}
				}()
				reopened.repairPage(ctx, nil)
				want = deleted
			}
			mu.Lock()
			got := append([]offer(nil), seen...)
			mu.Unlock()
			if mode == "restart" {
				got = got[1:]
			}
			if len(got) != 4 {
				t.Fatalf("got %d offers, want 2 keys x 2 peers: %+v", len(got), got)
			}
			for i, k := range keys {
				for peer := 1; peer <= 2; peer++ {
					if w := (offer{peer, string(k.Bytes), want[i].Tag, want[i].Present}); got[2*i+peer-1] != w {
						t.Fatalf("offer did not preserve the page's original association: got %+v, want %+v", got, w)
					}
					if e, err := s.nodes[peer].db.Sample(ctx, k); err != nil || !e.Equal(deleted[i]) {
						t.Fatalf("offer revived data on replica %d: %+v, %v", peer, e, err)
					}
				}
			}
			for i, round := range []uint64{(reserved - 3) / 3, 0} {
				_, expected, err := core.NextTag(2, 3, 0, round)
				if err != nil {
					t.Fatal(err)
				}
				if next := reserve(s.nodes[2], keys[i], 0); next != expected {
					t.Fatalf("repair allocated a writer round: got %d, want %d", next, expected)
				}
			}
		})
	}
}

func TestCompactionYieldsToForeground(t *testing.T) {
	a := activity{quietSince: time.Now().Add(-time.Hour)}
	finish := a.begin()
	a.compact(t.Context(), time.Minute, func(context.Context) { t.Error("admitted while foreground was active") })
	finish()
	a.compact(t.Context(), time.Minute, func(context.Context) { t.Error("admitted before the quiet interval") })
	a.quietSince = time.Now().Add(-time.Hour)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, result := make(chan struct{}), make(chan error, 1)
	go a.compact(ctx, time.Minute, func(compacting context.Context) {
		close(started)
		<-compacting.Done()
		result <- compacting.Err()
	})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("idle checkpoint never started")
	}
	finish = a.begin()
	defer finish()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("foreground did not cancel the admitted checkpoint: %v", err)
	}
}
