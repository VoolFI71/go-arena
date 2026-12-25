// Package bench contains competitor benchmarks that require external
// dependencies (bytebufferpool). Kept in a separate module so the main
// go-arena library has zero external dependencies.
package bench

import (
	"bytes"
	"testing"

	arena "github.com/VoolFI71/go-arena"
	"github.com/valyala/bytebufferpool"
)

var (
	sinkString string
	sinkLen    int
)

// BenchmarkBufferCompetitors compares three strategies for converting a large
// []byte payload to string without permanent heap allocations.
//
//   - RuntimeBytesToString: standard string(b) — always allocates
//   - bytebufferpool:       pool of *ByteBuffer with manual Write + string()
//   - GoArena:              arena.AllocBytesToString — zero allocs, zero GC
//
// Run with:
//
//	go test -run=^$ -bench=BenchmarkBufferCompetitors -benchmem -benchtime=1s
func BenchmarkBufferCompetitors(b *testing.B) {
	payload := bytes.Repeat([]byte("x"), 4096)

	b.Run("RuntimeBytesToString", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s := string(payload)
			sinkString = s
			sinkLen = len(s)
		}
	})

	b.Run("bytebufferpool", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			buf := bytebufferpool.Get()
			buf.Write(payload)
			s := string(buf.B)
			sinkString = s
			sinkLen = len(s)
			bytebufferpool.Put(buf)
		}
	})

	b.Run("GoArena", func(b *testing.B) {
		mem := arena.NewArena(64*1024, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			mem.Reset()
			s := mem.AllocBytesToString(payload)
			sinkString = s
			sinkLen = len(s)
		}
	})
}
