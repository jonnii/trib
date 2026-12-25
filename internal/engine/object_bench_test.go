package engine

import (
	"fmt"
	"strings"
	"testing"
)

// Compare cold lookups without the engine's answer cache. Each batch starts
// one Git process, just like reportBlobs when catching up with a watcher.
func BenchmarkReportReads(b *testing.B) {
	r := Repo{Dir: b.TempDir()}
	if _, err := r.run("init", "-q"); err != nil {
		b.Fatal(err)
	}
	var commits, reports []string
	for i := range 64 {
		report := fmt.Sprintf(`{"n":%d,"state":"checking"}`, i)
		id, err := r.addReport(b.Context(), report)
		if err != nil {
			b.Fatal(err)
		}
		commits = append(commits, id)
		reports = append(reports, report)
	}
	for _, n := range []int{1, 8, 64} {
		b.Run(fmt.Sprintf("%d/loose", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				for i, id := range commits[:n] {
					got, ok := r.read([]string{"cat-file", "blob", id + ":" + reportFile})
					if !ok || got != reports[i] {
						b.Fatalf("read %d: %q", i, got)
					}
				}
			}
		})
		b.Run(fmt.Sprintf("%d/batch", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				got, err := r.reportBlobs(commits[:n])
				if err != nil {
					b.Fatal(err)
				}
				for i, data := range got {
					if data != reports[i] {
						b.Fatalf("read %d: %q", i, data)
					}
				}
			}
		})
	}
}

func BenchmarkReportPack(b *testing.B) {
	repo := Repo{Dir: b.TempDir()}
	if _, err := repo.run("init", "-q"); err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{1, 32, 1024} {
		var rows []string
		for i := range n {
			rows = append(rows, fmt.Sprintf(`{"branch":"topic/%d","head":"%040x","state":"waiting"}`, i, i))
		}
		report := "[" + strings.Join(rows, ",") + "]"
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			b.ReportAllocs()
			var size int
			for b.Loop() {
				pack := reportBatch{repo: repo}
				pack.commit(progressSubject, report)
				size = pack.storage.(*reportPack).data.Len()
			}
			b.ReportMetric(float64(size), "bytes/pack")
		})
	}
}
