# Go Arena: High-Performance Bump-Pointer & Off-Heap Allocator

<p align="center">
  <b>English</b> | <a href="README.ru.md">Русский 🇷🇺</a>
</p>

[![CI](https://github.com/VoolFI71/go-arena/actions/workflows/ci.yml/badge.svg)](https://github.com/VoolFI71/go-arena/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/VoolFI71/go-arena.svg)](https://pkg.go.dev/github.com/VoolFI71/go-arena)
![Go Version](https://img.shields.io/badge/Go-1.21+-00ADD8?logo=go&logoColor=white)
[![Go Report Card](https://goreportcard.com/badge/github.com/VoolFI71/go-arena)](https://goreportcard.com/report/github.com/VoolFI71/go-arena)

**Go Arena** is a zero-dependency bump-pointer memory allocator for Go designed for latency-sensitive services (high-throughput HTTP/RPC servers, parsers, game loops, telemetry pipelines).

Go's `GOEXPERIMENT=arenas` remains experimental and unavailable in standard builds. `go-arena` gives you an explicit O(1) `Reset()` lifecycle today in two modes:

- **On-Heap (`NewArena`, `NewArenaPool`)** — chunks are `noscan` `[]byte` slabs on the Go heap. The GC does not scan objects allocated inside the arena, replacing millions of small heap objects with a few reusable slabs.
- **Off-Heap (`NewArenaOffHeap`, `NewArenaPoolOffHeap`)** — chunks are allocated directly from the OS (`mmap` on Linux/macOS/BSD, `VirtualAlloc` on Windows). Data memory is completely invisible to the Go GC and `GOMEMLIMIT` (**true zero-GC** for payload memory; requires `Close()`).

---

## Benchmarks

Measured on **12th Gen Intel Core i5-12450H (Windows/amd64)**. Lower is better.

### 1. Stress Test (Simulated HTTP Server)
Log parsing + DTO allocation across 1,000,000 requests (100 workers, 5M live background heap objects):

| Metric | Standard Heap | Go Arena | Result |
|---|---|---|---|
| Throughput | 53,251 RPS | 104,454 RPS | ~2x faster |
| Max Latency | 378 ms | 72 ms | ~5.2x lower |
| p99 Latency | 5.6 ms | 2.5 ms | ~2.2x lower |
| GC Scan Pressure | High | Minimal (`noscan` / off-heap) | Stable tail latency |

### 2. Microbenchmarks (1,000,000 ops)

| Operation (1M ops) | Standard Go (Runtime) | Go Arena | Speedup | Allocs/Op (Arena) |
|---|---|---|---|---|
| Struct Allocation | 35.3 ns/op | 7.5 ns/op | ~4.7x | 0 |
| String Copy | 17.1 ns/op | 6.5 ns/op | ~2.6x | 0 |
| Make Slice (1M len) | 4,467,774 ns/op | 7.4 ns/op | ~600,000x* | 0 |

> *Note: `MakeSlice` in Go Arena is O(1) (pointer bump without zeroing), while runtime `make` zeroes O(N) bytes.

<details>
<summary>Full raw output (1M ops)</summary>

```
BenchmarkNewObject/Runtime/1000000-12         34          35328644 ns/op        64000062 B/op    1000000 allocs/op
BenchmarkNewObject/Arena/1000000-12          138           7549980 ns/op               0 B/op          0 allocs/op
BenchmarkAllocString/Runtime/1000000-12       78          17134946 ns/op        32000003 B/op    1000000 allocs/op
BenchmarkAllocString/Arena/1000000-12        202           6577214 ns/op               0 B/op          0 allocs/op
BenchmarkMakeSlice/Runtime/1000000-12        241           4467774 ns/op        56000512 B/op          1 allocs/op
BenchmarkMakeSlice/Arena/1000000-12      157475995                7.408 ns/op           0 B/op          0 allocs/op
```
</details>

### 3. Competitor Benchmarks (`sync.Pool` & `bytebufferpool`)

**256 `User` structs per request (`BenchmarkAllocationCompetitors`):**

| Strategy | Time/Op | Bytes/Op | Allocs/Op |
|---|---|---|---|
| `RuntimeHeap` (`new(User)`) | 9,871 ns/op | 16,384 B/op | 256 |
| `sync.Pool` (per-object pool) | 3,489 ns/op | 0 B/op | 0 |
| `GoArenaPool` | **1,921 ns/op** | **0 B/op** | **0** |

**4 KB `[]byte` to `string` conversion (`BenchmarkBufferCompetitors` in `bench/`):**

| Strategy | Time/Op | Bytes/Op | Allocs/Op |
|---|---|---|---|
| `string(payload)` | 1,914 ns/op | 4,096 B/op | 1 |
| `valyala/bytebufferpool` + `string()` | 1,926 ns/op | 4,098 B/op | 1 |
| `GoArena` (`AllocBytesToString`) | **40.95 ns/op** | **0 B/op** | **0** |

Run locally:

```bash
# Main module benchmarks (sync.Pool, throughput, raw vs pool)
go test -run=^$ -bench="Benchmark(AllocationCompetitors|ArenaPoolThroughput|ArenaPoolVsRaw)" -benchtime=200ms -benchmem .

# External competitor benchmarks (bytebufferpool) in bench/ submodule
cd bench && go test -run=^$ -bench=BenchmarkBufferCompetitors -benchtime=200ms -benchmem .
```

---

## Installation

```bash
go get github.com/VoolFI71/go-arena
```

---

## Examples

### 1. HTTP / RPC Server (On-Heap `ArenaPool`)
Ideal for request-scoped allocations where you want minimal GC pressure without manual `Close()`.

```go
package main

import "github.com/VoolFI71/go-arena"

type UserData struct {
	ID   int
	Name string
}

// 64 KB initial chunk, default maxRetained = 10 * chunkSize.
var pool = arena.NewArenaPool(64*1024, 0)

func HandleRequest(body []byte) {
	mem := pool.Get()
	defer pool.Put(mem) // O(1) Reset + return to pool

	u := arena.New[UserData](mem)
	u.ID = 1
	u.Name = mem.AllocBytesToString(body)
	// ... process u within request scope ...
}
```

### 2. True Zero-GC with Off-Heap Pool (`NewArenaPoolOffHeap`)
Allocates chunks directly from the OS (`mmap` / `VirtualAlloc`) so the Go GC never sees or tracks the memory.

```go
package main

import "github.com/VoolFI71/go-arena"

func main() {
	pool := arena.NewArenaPoolOffHeap(64*1024, 512*1024)
	defer pool.Close() // releases all OS memory held by idle arenas

	// Optional: tune max idle arenas kept in the pool (default: max(GOMAXPROCS*4, 64))
	pool.SetMaxIdleArenas(32)

	// Use TryGet() when you want explicit OS allocation error handling
	mem, err := pool.TryGet()
	if err != nil {
		panic(err)
	}
	defer pool.Put(mem)

	buf := mem.AllocBytes(1024)
	_ = buf
}
```

### 3. Slices (`MakeSlice` + `Append`)

```go
func DynamicWork(mem *arena.Arena) {
	items := arena.MakeSlice[int](mem, 0, 10)
	for i := 0; i < 100; i++ {
		items = arena.Append(mem, items, i) // grows inside arena
	}
}
```

### 4. Single-Goroutine Loop (`Reset`)

```go
func Worker() {
	mem := arena.NewArena(1024*1024, 0) // 1 MB chunk
	for i := 0; i < 1000; i++ {
		processIteration(mem)
		mem.Reset() // O(1) cursor reset
	}
}
```

---

## When to Use (and When NOT to Use)

**Great fit:**
- Request-scoped DTOs, ASTs, parsed payloads, temporary slices and strings that die at the end of a request/frame/batch.
- Large temporary buffers where standard `make([]byte, n)` zeroing shows up in CPU profiles.
- Services hitting `GOGC` / `GOMEMLIMIT` pressure from millions of short-lived objects.

**Not a good fit:**
- Long-lived data that outlives the request/batch (you would have to copy/serialize it out anyway).
- Structures that store pointers to arbitrary Go heap objects (see *GC Blindness* below).
- Simple single-object reuse where a plain `sync.Pool` of one struct type is already sufficient.

---

## The Safety Contract

Manual/region memory management requires strict lifetime discipline:

1. **Scope Limit**: Never keep or return pointers, slices, or strings backed by an arena after `Reset()`, `pool.Put()`, or `Close()`.
2. **Concurrency**: `Arena` is **not** thread-safe. Use one arena per goroutine or obtain arenas via `ArenaPool`.
3. **GC Blindness (No Heap Pointers Inside Arena)**: Arena chunks are invisible to GC tracing. **Never** store pointers to Go heap objects (e.g. `*MyStruct` allocated via `&MyStruct{}`) inside arena-allocated structs — the GC cannot see those references and may prematurely collect the heap object. Intra-arena pointers/strings/slices (all allocated inside the same arena) are fine while the arena is alive.
4. **Unzeroed Memory (`Reset()` does NOT clear bytes)**:
   - `AllocBytes(n)`, `New[T]`, and `MakeSlice[T](a, len, cap)` with `len > 0` may return memory containing residual bytes from a previous cycle.
   - Always initialize **every** struct field (especially `string`, slices, pointers, and optional fields) and overwrite `[]byte` buffers before reading or returning data to prevent bugs or cross-request data leaks.
5. **Off-Heap Cleanup**: Always call `Close()` on off-heap arenas (`NewArenaOffHeap`) and off-heap pools (`NewArenaPoolOffHeap`) when done to release OS virtual memory.

---

## API Reference

### Constructors & Typed Allocators
- `NewArena(size, maxRetained int) *Arena` — on-heap arena (`maxRetained <= 0` defaults to `10 * size`).
- `NewArenaOffHeap(size, maxRetained int) (*Arena, error)` — OS-backed off-heap arena (`mmap` / `VirtualAlloc`).
- `New[T any](a *Arena) *T` — allocates aligned space for `T` inside the arena (unzeroed after `Reset`).
- `MakeSlice[T any](a *Arena, length, capacity int) []T` — allocates a typed slice in the arena.
- `Append[T any](a *Arena, slice []T, items ...T) []T` — grows slices inside the arena when capacity is exceeded.

### `*Arena` Methods
- `AllocString(s string) string` — copies string bytes into the arena.
- `AllocBytesToString(b []byte) string` — copies `[]byte` into the arena and returns a `string`.
- `AllocBytes(n int) []byte` — reserves `n` raw bytes in the arena.
- `Reset()` — resets the allocation cursor in O(1) and trims chunks exceeding `maxRetained`.
- `Close() error` — releases OS memory for off-heap arenas (no-op for on-heap arenas).
- `UsedBytes() int` — returns bytes consumed in the current cycle.

### `*ArenaPool`
- `NewArenaPool(chunkSize, maxRetained int) *ArenaPool` — thread-safe on-heap pool backed by `sync.Pool`.
- `NewArenaPoolOffHeap(chunkSize, maxRetained int) *ArenaPool` — thread-safe off-heap pool with bounded idle retention.
- `Get() *Arena` / `TryGet() (*Arena, error)` — acquires an arena from the pool.
- `Put(a *Arena)` — resets and returns the arena to the pool (validates off-heap mode and closed state).
- `SetMaxIdleArenas(n int)` — sets max retained idle off-heap arenas.
- `Close() error` — frees all idle arenas in an off-heap pool.
- `MetricsSnapshot() PoolMetricsSnapshot` — atomic snapshot of `TotalCapacityBytes`, `ActiveArenas`, `GetCount`, and `TotalUsedBytes`.

---

## Architecture

- `Arena` manages a slice of memory chunks (`[][]byte`) and caches the active chunk's base pointer, end capacity, and bump offset in its hot fields.
- On-heap chunks use `make([]byte, size)` (`noscan` memory); off-heap chunks call OS virtual memory primitives ([`mem_unix.go`](mem_unix.go) / [`mem_windows.go`](mem_windows.go)).
- `Reset()` rewinds the cursor in O(1) and retains chunks up to `maxRetain` for instant reuse.
- Public API signatures are compile-checked in [`api_contract_test.go`](api_contract_test.go).

## API Stability & License

- Current stability level: **v0** (pre-1.0, SemVer).
- License: **MIT** ([LICENSE](LICENSE)).
