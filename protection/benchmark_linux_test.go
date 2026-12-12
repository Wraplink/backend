package protection

import (
	"fmt"
	"runtime"
	"strings"

	"syscall"
	"testing"
	"time"
)

func cpu() int64 {
	var u syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return u.Utime.Nano() + u.Stime.Nano()
}
func BenchmarkSnapshot(b *testing.B) {
	for _, n := range []int{100000, 500000, 1000000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			var buf strings.Builder
			for i := range n {
				fmt.Fprintf(&buf, "d%07d.example.test\n", i)
			}
			data := []byte(buf.String())
			hash := Digest(data)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			c := cpu()
			idx, err := Load(data, hash)
			if err != nil {
				b.Fatal(err)
			}
			elapsed := time.Since(start)
			used := cpu() - c
			runtime.GC()
			runtime.ReadMemStats(&after)
			runtime.KeepAlive(data)
			b.Logf("load=%v cpu=%v heap_delta=%d", elapsed, time.Duration(used), int64(after.HeapAlloc)-int64(before.HeapAlloc))
			for _, enabled := range []bool{false, true} {
				snap, _ := Build(1, Settings{Enabled: enabled, Modes: map[string]Mode{"proxy": {Adult: true}}}, idx)
				b.Run(fmt.Sprint(enabled), func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						snap.Decide("proxy", "img.d0000123.example.test")
					}
				})
			}
		})
	}
}
