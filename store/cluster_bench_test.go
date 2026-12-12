package store

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/anaregdesign/knot/store/internal/core"
)

func BenchmarkThreeStore(b *testing.B) {
	for _, profile := range []string{"hot", "mixed", "failure-recovery", "compact", "key-order"} {
		b.Run(profile, func(b *testing.B) {
			s := startTestStores(b)
			ctx, cancel := context.WithTimeout(b.Context(), 2*time.Minute)
			defer cancel()
			payload := bytes.Repeat([]byte{42}, 1024)
			for i := range 16 {
				if err := s.clients[0].Put(ctx, "bench", []byte(fmt.Sprintf("key-%02d", i)), payload); err != nil {
					b.Fatal(err)
				}
			}
			hot := []byte("key-00")
			samples := make([]time.Duration, 0, b.N)
			failures := 0
			recovery := time.Duration(0)
			catchUp := core.Key{Space: "bench", Bytes: []byte("catch-up")}
			var compactDone chan error
			b.ResetTimer()
			for i := range b.N {
				if i == b.N/3 {
					switch profile {
					case "failure-recovery":
						if b.N >= 3 {
							s.faults.isolated.Store(3)
							b.StopTimer()
							if err := s.clients[0].Put(ctx, catchUp.Space, catchUp.Bytes, payload); err != nil {
								b.Fatal(err)
							}
							b.StartTimer()
						}
					case "compact", "key-order":
						compactDone = make(chan error, 1)
						launched := make(chan struct{})
						go func() {
							n := s.nodes[0]
							close(launched)
							ran, err := n.db.TryCompact(ctx, n.config.DB, profile == "key-order", 0)
							if err == nil && !ran {
								err = fmt.Errorf("checkpoint requires additional free space")
							}
							compactDone <- err
						}()
						<-launched
					}
				}
				if b.N >= 3 && i == 2*b.N/3 && profile == "failure-recovery" {
					b.StopTimer()
					started := time.Now()
					s.faults.isolated.Store(0)
					await(b, "repaired background benchmark record", func() bool {
						row, err := s.nodes[2].db.Sample(ctx, catchUp)
						return err == nil && row.Present && bytes.Equal(row.Value, payload)
					})
					recovery = time.Since(started)
					b.StartTimer()
				}
				client := s.clients[i%len(s.clients)]
				var err error
				started := time.Now()
				switch {
				case profile == "mixed" && i%10 == 0:
					err = client.Delete(ctx, "bench", hot)
				case profile == "mixed" && i%10 < 4:
					err = client.Put(ctx, "bench", hot, payload)
				default:
					_, _, err = client.Read(ctx, "bench", hot)
				}
				samples = append(samples, time.Since(started))
				if err != nil {
					failures++
					if profile != "failure-recovery" {
						b.Fatal(err)
					}
				}
			}
			b.StopTimer()
			if compactDone != nil {
				if err := <-compactDone; err != nil {
					b.Fatal(err)
				}
				b.ReportMetric(1, "checkpoints")
			}
			slices.Sort(samples)
			index := len(samples) - len(samples)/100 - 1
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "ops/s")
			b.ReportMetric(float64(samples[index])/float64(time.Microsecond), "p99-us")
			b.ReportMetric(100*float64(failures)/float64(b.N), "error-%")
			if recovery > 0 {
				b.ReportMetric(float64(recovery)/float64(time.Millisecond), "recovery-ms")
			}
		})
	}
}
