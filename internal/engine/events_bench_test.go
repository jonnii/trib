package engine

import (
	"encoding/json"
	"fmt"
	"testing"
)

// Use the same history for every run. Git transport and check execution are
// measured separately by load.
func BenchmarkEvents(b *testing.B) {
	for _, size := range []int{100, 1000, 10000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			log := newEventLog(Repo{}, "main")
			history := make([]Event, 0, size)
			for i := range size {
				commit := fmt.Sprintf("%040x", i+1)
				report := fmt.Appendf(nil, `{"head":"%s","waiting":%d}`, commit, i%20)
				events := changing([]Event{{Kind: WorkLanded, Branch: fmt.Sprintf("work/%d", i), Commit: commit}}, "queue/main", report)
				batch, _, err := log.batch(events)
				if err != nil {
					b.Fatal(err)
				}
				if err := log.take(batch); err != nil {
					b.Fatal(err)
				}
				history = append(history, batch...)
			}
			data, err := json.Marshal(history)
			if err != nil {
				b.Fatal(err)
			}
			b.Run("encode", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(data)))
				for b.Loop() {
					if _, err := json.Marshal(history); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("replay", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(data)))
				for b.Loop() {
					var events []Event
					if err := json.Unmarshal(data, &events); err != nil {
						b.Fatal(err)
					}
					reader := newEventLog(Repo{}, "main")
					if err := reader.take(events); err != nil {
						b.Fatal(err)
					}
					if reader.last != int64(size) {
						b.Fatal(reader.last)
					}
				}
			})
			if size >= 2*keepEvents {
				b.Run("compact", func(b *testing.B) {
					batch := []Event{{N: int64(size + 1), Kind: CheckStarted}}
					b.ReportAllocs()
					for b.Loop() {
						log.shorten(batch, log.state)
					}
				})
			}
		})
	}
}
