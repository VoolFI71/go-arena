package arena

import (
	"math"
	"strings"
	"sync"
	"testing"
	"unsafe"
)

func mustPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected panic", name)
		}
	}()
	fn()
}

func TestNewArenaPanicsOnInvalidSize(t *testing.T) {
	mustPanic(t, "zero size", func() {
		_ = NewArena(0, 0)
	})
	mustPanic(t, "negative size", func() {
		_ = NewArena(-1, 0)
	})
}

func TestNewArenaUsesDefaultMaxRetained(t *testing.T) {
	a := NewArena(128, 0)
	if a.maxRetain != 1280 {
		t.Fatalf("unexpected maxRetain: got %d, want %d", a.maxRetain, 1280)
	}
}

func TestAllocStringCopiesInput(t *testing.T) {
	a := NewArena(256, 0)
	src := []byte("hello")
	out := a.AllocBytesToString(src)
	src[0] = 'j'

	if out != "hello" {
		t.Fatalf("arena string should not change with source mutation: got %q", out)
	}
}

func TestAllocBytesToStringCopiesInput(t *testing.T) {
	a := NewArena(256, 0)
	src := []byte("payload")
	out := a.AllocBytesToString(src)
	src[1] = 'X'

	if out != "payload" {
		t.Fatalf("expected copied string, got %q", out)
	}
}

func TestResetResetsUsedBytesAndCursor(t *testing.T) {
	a := NewArena(64, 128)
	_ = a.AllocString(strings.Repeat("x", 80)) // force growth
	if a.UsedBytes() == 0 {
		t.Fatal("expected used bytes before reset")
	}

	a.Reset()
	if a.UsedBytes() != 0 {
		t.Fatalf("expected used bytes to be zero after reset, got %d", a.UsedBytes())
	}
	if a.chunkIndex != 0 || a.offset != 0 {
		t.Fatalf("expected cursor reset, got chunkIndex=%d offset=%d", a.chunkIndex, a.offset)
	}
}

func TestResetTrimsRetainedMemory(t *testing.T) {
	a := NewArena(64, 96)
	_ = a.AllocString(strings.Repeat("a", 60))
	_ = a.AllocString(strings.Repeat("b", 60))
	_ = a.AllocString(strings.Repeat("c", 60))
	if len(a.chunks) < 2 {
		t.Fatalf("expected multiple chunks before trim, got %d", len(a.chunks))
	}

	a.Reset()
	retained := 0
	for _, c := range a.chunks {
		retained += cap(c)
	}
	if retained > a.maxRetain {
		t.Fatalf("retained bytes %d exceed maxRetain %d (chunks=%d)", retained, a.maxRetain, len(a.chunks))
	}
}

func TestMakeSliceAndAppendPreserveData(t *testing.T) {
	a := NewArena(256, 0)
	items := MakeSlice[int](a, 0, 2)
	items = Append(a, items, 1, 2, 3, 4)
	want := []int{1, 2, 3, 4}
	if len(items) != len(want) {
		t.Fatalf("unexpected len: got %d, want %d", len(items), len(want))
	}
	for i := range want {
		if items[i] != want[i] {
			t.Fatalf("unexpected value at %d: got %d, want %d", i, items[i], want[i])
		}
	}
}

func TestMakeSliceZeroCapacityReturnsNil(t *testing.T) {
	a := NewArena(128, 0)
	s := MakeSlice[int](a, 0, 0)
	if s != nil {
		t.Fatalf("expected nil slice for zero capacity, got len=%d cap=%d", len(s), cap(s))
	}
}

func TestMakeSlicePanicsOnInvalidArgs(t *testing.T) {
	a := NewArena(128, 0)
	mustPanic(t, "negative len", func() {
		_ = MakeSlice[int](a, -1, 0)
	})
	mustPanic(t, "cap smaller than len", func() {
		_ = MakeSlice[int](a, 2, 1)
	})
}

func TestNewZeroSizedType(t *testing.T) {
	type zero struct{}

	a := NewArena(64, 0)
	v := New[zero](a)
	if v == nil {
		t.Fatal("expected non-nil pointer for zero-sized type")
	}
	if a.UsedBytes() != 0 {
		t.Fatalf("zero-sized allocation should not consume arena bytes, got %d", a.UsedBytes())
	}
}

func TestArenaPoolMetricsSnapshot(t *testing.T) {
	p := NewArenaPool(256, 0)
	mem := p.Get()
	_ = New[User](mem)
	p.Put(mem)

	s := p.MetricsSnapshot()
	if s.GetCount == 0 {
		t.Fatal("expected GetCount > 0")
	}
	if s.ActiveArenas != 0 {
		t.Fatalf("expected no active arenas, got %d", s.ActiveArenas)
	}
	if s.TotalCapacityBytes == 0 {
		t.Fatal("expected capacity metrics to be tracked")
	}
}

// TestArenaPoolConcurrentGetPut verifies that concurrent Get/Put cycles do not
// produce data races and that pool metrics stay consistent.
// Run with: go test -race -run TestArenaPoolConcurrentGetPut
func TestArenaPoolConcurrentGetPut(t *testing.T) {
	const (
		goroutines    = 64
		opsPerRoutine = 200
		chunkSize     = 16 * 1024
	)

	p := NewArenaPool(chunkSize, 0)

	var wg sync.WaitGroup
	wg.Add(goroutines)

	for i := 0; i < goroutines; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < opsPerRoutine; j++ {
				mem := p.Get()

				// Typical per-request work: a struct + a string.
				u := New[User](mem)
				u.ID = id*opsPerRoutine + j
				u.Name = mem.AllocString("concurrent-test-payload")

				// A small slice to exercise MakeSlice path.
				sl := MakeSlice[int](mem, 4, 8)
				for k := range sl {
					sl[k] = k
				}

				p.Put(mem)
			}
		}(i)
	}

	wg.Wait()

	snap := p.MetricsSnapshot()
	totalOps := uint64(goroutines * opsPerRoutine)

	if snap.GetCount != totalOps {
		t.Errorf("GetCount: got %d, want %d", snap.GetCount, totalOps)
	}
	if snap.ActiveArenas != 0 {
		t.Errorf("ActiveArenas after all Put: got %d, want 0", snap.ActiveArenas)
	}
	if snap.TotalCapacityBytes == 0 {
		t.Error("TotalCapacityBytes must be > 0 after pool use")
	}
}

// aligned8 has 8-byte alignment (float64 field).
type aligned8 struct {
	v float64
}

// aligned1 has 1-byte alignment.
type aligned1 struct {
	b byte
}

// aligned16 is a manually aligned-16 struct via array of uint64.
// On amd64 unsafe.Alignof returns 8, but the test still checks the general rule.
type aligned16 struct {
	a, b uint64
}

// TestAllocAlignment verifies that New[T] and MakeSlice[T] return pointers that
// satisfy the alignment requirement of the allocated type.
func TestAllocAlignment(t *testing.T) {
	a := NewArena(4096, 0)

	t.Run("New[byte]", func(t *testing.T) {
		for i := 0; i < 16; i++ {
			p := New[byte](a)
			addr := uintptr(unsafe.Pointer(p))
			want := unsafe.Alignof(*p)
			if addr%uintptr(want) != 0 {
				t.Fatalf("iter %d: address 0x%x not aligned to %d", i, addr, want)
			}
		}
	})

	t.Run("New[aligned8]", func(t *testing.T) {
		// Interleave byte allocations to stress padding logic.
		for i := 0; i < 16; i++ {
			_ = New[byte](a)
			p := New[aligned8](a)
			addr := uintptr(unsafe.Pointer(p))
			want := unsafe.Alignof(*p)
			if addr%uintptr(want) != 0 {
				t.Fatalf("iter %d: address 0x%x not aligned to %d", i, addr, want)
			}
		}
	})

	t.Run("New[aligned1]", func(t *testing.T) {
		for i := 0; i < 32; i++ {
			p := New[aligned1](a)
			addr := uintptr(unsafe.Pointer(p))
			want := unsafe.Alignof(*p)
			if addr%uintptr(want) != 0 {
				t.Fatalf("iter %d: address 0x%x not aligned to %d", i, addr, want)
			}
		}
	})

	t.Run("New[uint64]", func(t *testing.T) {
		for i := 0; i < 16; i++ {
			// Introduce misalignment pressure with a byte alloc.
			_ = New[byte](a)
			p := New[uint64](a)
			addr := uintptr(unsafe.Pointer(p))
			want := unsafe.Alignof(*p)
			if addr%uintptr(want) != 0 {
				t.Fatalf("iter %d: address 0x%x not aligned to %d", i, addr, want)
			}
		}
	})

	t.Run("MakeSlice[float64]", func(t *testing.T) {
		for i := 0; i < 8; i++ {
			_ = New[byte](a) // misalign intentionally
			sl := MakeSlice[float64](a, 4, 4)
			if len(sl) == 0 {
				t.Fatal("expected non-empty slice")
			}
			addr := uintptr(unsafe.Pointer(&sl[0]))
			var dummy float64
			want := unsafe.Alignof(dummy)
			if addr%uintptr(want) != 0 {
				t.Fatalf("iter %d: slice base address 0x%x not aligned to %d", i, addr, want)
			}
		}
	})

	t.Run("AlignmentAcrossChunkBoundary", func(t *testing.T) {
		// Small arena to force chunk allocation and verify alignment holds
		// even for the first object in a fresh chunk.
		small := NewArena(64, 0)
		for i := 0; i < 10; i++ {
			_ = New[byte](small)           // nudge offset
			p := New[aligned8](small)
			addr := uintptr(unsafe.Pointer(p))
			want := unsafe.Alignof(*p)
			if addr%uintptr(want) != 0 {
				t.Fatalf("chunk boundary iter %d: address 0x%x not aligned to %d", i, addr, want)
			}
		}
	})
}

// TestAllocBytesZeroReturnsNil checks that AllocBytes(0) returns nil.
func TestAllocBytesZeroReturnsNil(t *testing.T) {
	a := NewArena(64, 0)
	b := a.AllocBytes(0)
	if b != nil {
		t.Fatalf("expected nil for n=0, got len=%d cap=%d", len(b), cap(b))
	}
}

// TestAllocBytesPanicsOnNegative checks that AllocBytes panics for n < 0.
func TestAllocBytesPanicsOnNegative(t *testing.T) {
	mustPanic(t, "negative size", func() {
		a := NewArena(64, 0)
		_ = a.AllocBytes(-1)
	})
}

// TestAllocBytesLengthAndCapacity checks that the returned slice has the
// requested length and capacity (both must equal n).
func TestAllocBytesLengthAndCapacity(t *testing.T) {
	a := NewArena(256, 0)
	for _, n := range []int{1, 7, 16, 100, 255} {
		b := a.AllocBytes(n)
		if len(b) != n {
			t.Errorf("n=%d: len=%d, want %d", n, len(b), n)
		}
		if cap(b) != n {
			t.Errorf("n=%d: cap=%d, want %d", n, cap(b), n)
		}
	}
}

// TestAllocBytesWriteRead verifies that data written into the slice is
// readable back correctly.
func TestAllocBytesWriteRead(t *testing.T) {
	a := NewArena(256, 0)
	b := a.AllocBytes(5)
	copy(b, "hello")
	if string(b) != "hello" {
		t.Fatalf("expected %q, got %q", "hello", string(b))
	}
}

// TestAllocBytesIsolation checks that two consecutive AllocBytes calls return
// non-overlapping slices.
func TestAllocBytesIsolation(t *testing.T) {
	a := NewArena(256, 0)
	x := a.AllocBytes(8)
	y := a.AllocBytes(8)

	for i := range x {
		x[i] = 0xAA
	}
	for i := range y {
		y[i] = 0xBB
	}

	for i, v := range x {
		if v != 0xAA {
			t.Fatalf("x[%d] corrupted: got 0x%x, want 0xAA", i, v)
		}
	}
}

// TestAllocBytesAccountedInUsedBytes checks that AllocBytes contributes to UsedBytes.
func TestAllocBytesAccountedInUsedBytes(t *testing.T) {
	a := NewArena(256, 0)
	before := a.UsedBytes()
	const n = 64
	_ = a.AllocBytes(n)
	after := a.UsedBytes()
	if after-before < n {
		t.Fatalf("UsedBytes delta too small: before=%d after=%d, want delta>=%d", before, after, n)
	}
}

// TestAllocBytesAcrossChunkBoundary checks that AllocBytes works correctly
// when it triggers a chunk growth.
func TestAllocBytesAcrossChunkBoundary(t *testing.T) {
	const chunkSize = 32
	a := NewArena(chunkSize, 0)

	// Fill first chunk almost full.
	_ = a.AllocBytes(chunkSize - 1)

	// This allocation must cross into a new chunk.
	const bigN = 64
	b := a.AllocBytes(bigN)
	if len(b) != bigN {
		t.Fatalf("expected len=%d after chunk growth, got %d", bigN, len(b))
	}
	copy(b, strings.Repeat("z", bigN))
	for i, v := range b {
		if v != 'z' {
			t.Fatalf("b[%d] = %q after chunk growth, want 'z'", i, v)
		}
	}

}

// ---------------------------------------------------------------------------
// Off-heap tests
// ---------------------------------------------------------------------------

// TestOffHeapArenaBasic verifies that NewArenaOffHeap allocates correctly
// and Close frees OS memory without error.
func TestOffHeapArenaBasic(t *testing.T) {
	a, err := NewArenaOffHeap(4096, 0)
	if err != nil {
		t.Fatalf("NewArenaOffHeap: %v", err)
	}
	defer func() {
		if err := a.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	u := New[User](a)
	u.ID = 42
	u.Name = a.AllocString("off-heap-name")

	if u.ID != 42 {
		t.Fatalf("expected ID=42, got %d", u.ID)
	}
	if u.Name != "off-heap-name" {
		t.Fatalf("expected Name=%q, got %q", "off-heap-name", u.Name)
	}
}

// TestOffHeapArenaReset checks that Reset works correctly for off-heap arenas.
func TestOffHeapArenaReset(t *testing.T) {
	a, err := NewArenaOffHeap(64, 256)
	if err != nil {
		t.Fatalf("NewArenaOffHeap: %v", err)
	}
	defer a.Close()

	for i := 0; i < 10; i++ {
		_ = New[User](a)
	}
	if a.UsedBytes() == 0 {
		t.Fatal("expected non-zero UsedBytes before Reset")
	}
	a.Reset()
	if a.UsedBytes() != 0 {
		t.Fatalf("expected 0 UsedBytes after Reset, got %d", a.UsedBytes())
	}
}

// TestOffHeapArenaMultiChunk verifies that off-heap arenas grow across chunk
// boundaries and all data remains readable.
func TestOffHeapArenaMultiChunk(t *testing.T) {
	a, err := NewArenaOffHeap(64, 0)
	if err != nil {
		t.Fatalf("NewArenaOffHeap: %v", err)
	}
	defer a.Close()

	const n = 20
	ptrs := make([]*int, n)
	for i := 0; i < n; i++ {
		p := New[int](a)
		*p = i
		ptrs[i] = p
	}
	for i, p := range ptrs {
		if *p != i {
			t.Fatalf("ptrs[%d] = %d, want %d", i, *p, i)
		}
	}
}

// TestOffHeapPoolGetPut verifies that the off-heap pool returns working arenas
// and Close releases all OS memory without error.
func TestOffHeapPoolGetPut(t *testing.T) {
	p := NewArenaPoolOffHeap(4096, 0)

	for i := 0; i < 5; i++ {
		mem := p.Get()
		u := New[User](mem)
		u.ID = i
		u.Name = mem.AllocString("pool-test")
		p.Put(mem)
	}

	snap := p.MetricsSnapshot()
	if snap.GetCount != 5 {
		t.Errorf("GetCount: got %d, want 5", snap.GetCount)
	}
	if snap.ActiveArenas != 0 {
		t.Errorf("ActiveArenas: got %d, want 0", snap.ActiveArenas)
	}
	if err := p.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// TestEnsureDoesNotOverwriteNewChunkAfterReset verifies that when Reset leaves
// smaller chunks ahead and an oversized allocation appends a new chunk at the
// end, chunkIndex advances to the new chunk instead of desynchronizing and
// overwriting it on the next growth.
// TestEnsureDoesNotOverwriteNewChunkAfterReset проверяет, что после Reset при
// пропуске слишком маленького следующего чанка chunkIndex указывает на новый
// добавленный чанк, а не рассинхронизируется с перезаписью памяти.
func TestEnsureDoesNotOverwriteNewChunkAfterReset(t *testing.T) {
	a := NewArena(64, 1024)

	// Grow to at least 2 chunks of 64 bytes: [C0(64), C1(64)].
	// Выращиваем арену минимум до 2 чанков по 64 байта.
	_ = a.AllocBytes(48)
	_ = a.AllocBytes(48)
	if len(a.chunks) < 2 {
		t.Fatalf("expected at least 2 chunks before Reset, got %d", len(a.chunks))
	}

	a.Reset()

	// Oversized allocation skips C1(64) and appends C2(128+) at the end.
	// Крупная аллокация пропускает C1(64) и добавляет новый чанк в конец.
	big := a.AllocBytes(128)
	for i := range big {
		big[i] = 0xAA
	}
	if a.chunkIndex != len(a.chunks)-1 {
		t.Fatalf("chunkIndex desync: got %d, want %d", a.chunkIndex, len(a.chunks)-1)
	}

	// Next allocation must move to a fresh chunk rather than overwriting big.
	// Следующая аллокация должна уйти в новый чанк, не перезаписывая big.
	next := a.AllocBytes(32)
	for i := range next {
		next[i] = 0xBB
	}

	for i, v := range big {
		if v != 0xAA {
			t.Fatalf("big[%d] was overwritten: got 0x%x, want 0xAA", i, v)
		}
	}
	for i, v := range next {
		if v != 0xBB {
			t.Fatalf("next[%d] unexpected value: got 0x%x, want 0xBB", i, v)
		}
	}
}

// TestGrowAndAllocExactChunkFitAndTinyBaseAlignment checks two cases:
// 1. Exact chunk-sized aligned allocation after an occupied chunk reuses/allocates
//    a chunk of exact chunkSize without adding +align overhead.
// 2. Tiny initial chunks (whose base address may be < 8-byte aligned) still
//    produce properly aligned uint64 pointers.
// TestGrowAndAllocExactChunkFitAndTinyBaseAlignment проверяет:
// 1. Аллокация ровно на размер чанка не раздувает новый чанк на лишний align.
// 2. Маленькие чанки с невыровненной базой всё равно дают выровненные указатели.
func TestGrowAndAllocExactChunkFitAndTinyBaseAlignment(t *testing.T) {
	a := NewArena(64, 0)
	_ = New[byte](a) // occupy 1 byte in chunk 0
	sl := MakeSlice[int64](a, 8, 8)
	if len(sl) != 8 {
		t.Fatalf("unexpected len: %d", len(sl))
	}
	if cap(a.chunks[1]) != 64 {
		t.Fatalf("expected exact chunkSize=64 without +align bloat, got %d", cap(a.chunks[1]))
	}
	if uintptr(unsafe.Pointer(&sl[0]))%unsafe.Alignof(int64(0)) != 0 {
		t.Fatalf("slice base pointer is not 8-byte aligned: %p", &sl[0])
	}

	tiny := NewArena(4, 0)
	for i := 0; i < 8; i++ {
		p := New[uint64](tiny)
		if uintptr(unsafe.Pointer(p))%unsafe.Alignof(*p) != 0 {
			t.Fatalf("iter %d: uint64 pointer %p is not 8-byte aligned", i, p)
		}
	}
}

// TestOverflowGuards verifies that huge size / capacity inputs fail cleanly
// instead of wrapping around signed int bounds.
// TestOverflowGuards проверяет защиту от переполнения int при больших размерах.
func TestOverflowGuards(t *testing.T) {
	if got := defaultMaxRetained(math.MaxInt / 2); got != math.MaxInt {
		t.Fatalf("expected clamped maxRetain=MaxInt, got %d", got)
	}

	a := NewArena(64, 0)
	mustPanic(t, "MakeSlice overflow", func() {
		_ = MakeSlice[uint64](a, 0, math.MaxInt/2)
	})
}

// TestArenaPoolGuardsAndCapacityTracking verifies TryGet, Put mismatch/closed
// protections, off-heap idle cap eviction, and TotalCapacityBytes tracking.
// TestArenaPoolGuardsAndCapacityTracking проверяет TryGet, защиту Put от
// несовпадения режима/закрытой арены, лимит off-heap пула и точность TotalCapacityBytes.
func TestArenaPoolGuardsAndCapacityTracking(t *testing.T) {
	p := NewArenaPoolOffHeap(128, 256)
	p.SetMaxIdleArenas(1)

	a1, err := p.TryGet()
	if err != nil {
		t.Fatalf("TryGet a1: %v", err)
	}
	a2, err := p.TryGet()
	if err != nil {
		t.Fatalf("TryGet a2: %v", err)
	}
	if got := p.MetricsSnapshot().TotalCapacityBytes; got != 256 {
		t.Fatalf("expected TotalCapacityBytes=256 for two arenas, got %d", got)
	}

	// Grow a1 past maxRetain so Reset trims it, and return both to pool.
	_ = a1.AllocBytes(512)
	p.Put(a1)
	p.Put(a2) // exceeds maxOffHeapIdle=1, so a2 must be closed and subtracted

	snap := p.MetricsSnapshot()
	if snap.ActiveArenas != 0 {
		t.Fatalf("expected ActiveArenas=0, got %d", snap.ActiveArenas)
	}
	if snap.TotalCapacityBytes == 0 || snap.TotalCapacityBytes > 256 {
		t.Fatalf("unexpected TotalCapacityBytes after trim and eviction: %d", snap.TotalCapacityBytes)
	}

	// Putting an already closed arena must not revive it or leave ActiveArenas != 0.
	a3, err := p.TryGet()
	if err != nil {
		t.Fatalf("TryGet a3: %v", err)
	}
	if err := a3.Close(); err != nil {
		t.Fatalf("a3.Close: %v", err)
	}
	mustPanic(t, "Reset on closed arena", func() {
		a3.Reset()
	})
	p.Put(a3)
	if got := p.MetricsSnapshot().ActiveArenas; got != 0 {
		t.Fatalf("expected ActiveArenas=0 after Put(closed), got %d", got)
	}

	// Mismatched on-heap vs off-heap Put must panic.
	onHeap := NewArena(128, 0)
	mustPanic(t, "on-heap into off-heap pool", func() {
		p.Put(onHeap)
	})

	if err := p.Close(); err != nil {
		t.Fatalf("p.Close: %v", err)
	}
	if got := p.MetricsSnapshot().TotalCapacityBytes; got != 0 {
		t.Fatalf("expected TotalCapacityBytes=0 after pool Close, got %d", got)
	}
	if _, err := p.TryGet(); err == nil {
		t.Fatal("expected error from TryGet after pool Close")
	}
}
