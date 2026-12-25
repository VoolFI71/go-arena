package arena

import (
	"fmt"
	"math"
	"unsafe"
)

// Arena holds memory chunks and allocation cursor. / Arena хранит набор чанков памяти и курсор выделения.
type Arena struct {
	_ [64]byte // false-sharing guard / защита от false sharing

	// --- hot path (touched on every allocation) ---
	offset   int            // Cursor inside current chunk. / Курсор внутри текущего чанка.
	curStart unsafe.Pointer // Pointer to current chunk start. / Указатель на начало текущего чанка.
	curEnd   int            // Cached cap() of current chunk. / Кэшированный cap() текущего чанка.

	// --- warm path (touched on chunk switch) ---
	chunkIndex int // Current chunk index. / Индекс текущего чанка.

	// --- cold path (touched only during growth / Reset) ---
	chunkSize int      // Base chunk size. / Базовый размер чанка.
	maxRetain int      // Retained memory after Reset. / Сколько памяти оставляем после Reset.
	chunks    [][]byte // Chunk storage. / Набор чанков памяти.
	poolCap   int      // Last capacity reported to ArenaPool metrics. / Последний учтённый пулом объём памяти.
	offHeap   bool     // If true, chunks are allocated via OS syscalls (invisible to GC).
	closed    bool     // True after Close() on off-heap arenas. / Флаг закрытия off-heap арены.

	_ [64]byte // false-sharing guard / защита от false sharing
}

// NewArena creates an arena backed by the Go heap (default). / NewArena создает арену на куче Go.
func NewArena(size int, maxRetained int) *Arena {
	a, err := newArena(size, maxRetained, false)
	if err != nil {
		panic(err)
	}
	return a
}

// NewArenaOffHeap creates an arena whose chunks are allocated directly from the
// OS (VirtualAlloc on Windows, mmap on Unix). The Go GC has zero knowledge of
// this memory: it does not count toward heap size, does not trigger GC cycles,
// and its contents are never scanned.
//
// IMPORTANT: Call Close() when the arena is no longer needed to release the OS
// memory. Forgetting to call Close() leaks OS memory for the lifetime of the
// process (the OS reclaims it on exit).
//
// NewArenaOffHeap создает арену, чьи чанки выделяются напрямую через ОС.
// GC не видит эту память совсем. Необходимо вызывать Close() по завершении.
func NewArenaOffHeap(size int, maxRetained int) (*Arena, error) {
	return newArena(size, maxRetained, true)
}

func defaultMaxRetained(size int) int {
	if size > math.MaxInt/10 {
		return math.MaxInt
	}
	return size * 10
}

func newArena(size int, maxRetained int, offHeap bool) (*Arena, error) {
	if size <= 0 {
		return nil, fmt.Errorf("arena: size must be positive, got %d", size)
	}
	if maxRetained <= 0 {
		maxRetained = defaultMaxRetained(size)
	}

	a := &Arena{
		chunkSize:  size,
		maxRetain:  maxRetained,
		chunks:     make([][]byte, 0, 64),
		offHeap:    offHeap,
	}

	firstChunk, err := a.newChunk(size)
	if err != nil {
		return nil, err
	}
	a.chunks = append(a.chunks, firstChunk)
	a.poolCap = cap(firstChunk)
	a.curStart = unsafe.Pointer(&firstChunk[0])
	a.curEnd = cap(firstChunk)
	return a, nil
}

func (a *Arena) capacityBytes() int {
	total := 0
	for _, c := range a.chunks {
		total += cap(c)
	}
	return total
}

// newChunk allocates a raw chunk either on the Go heap or off-heap.
func (a *Arena) newChunk(size int) ([]byte, error) {
	if a.offHeap {
		return sysAlloc(size)
	}
	return make([]byte, size), nil
}

// freeChunk releases a chunk. No-op for on-heap arenas (GC handles it).
func (a *Arena) freeChunk(b []byte) {
	if a.offHeap {
		_ = sysFree(b) // best-effort on reset path
	}
}

// Close releases all OS memory held by an off-heap arena.
// It is a no-op for regular (on-heap) arenas.
// After Close the arena must not be used.
//
// Close освобождает всю память ОС, удерживаемую off-heap ареной.
func (a *Arena) Close() error {
	if !a.offHeap || a.closed {
		return nil
	}
	a.closed = true
	var firstErr error
	for _, chunk := range a.chunks {
		if err := sysFree(chunk); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	a.chunks = nil
	a.curStart = nil
	a.curEnd = 0
	a.offset = 0
	a.chunkIndex = 0
	return firstErr
}

// Reset resets cursors and trims memory by limit. / Reset сбрасывает курсоры и подрезает память по лимиту.
func (a *Arena) Reset() {
	if a.closed {
		panic("arena: Reset called on closed arena")
	}
	a.chunkIndex = 0
	a.offset = 0

	if len(a.chunks) == 0 {
		firstChunk, err := a.newChunk(a.chunkSize)
		if err != nil {
			panic(err)
		}
		a.chunks = [][]byte{firstChunk}
		a.curStart = unsafe.Pointer(&firstChunk[0])
		a.curEnd = cap(firstChunk)
		return
	}

	if cap(a.chunks[0]) > a.maxRetain {
		// Free all existing chunks before replacing.
		for _, chunk := range a.chunks {
			a.freeChunk(chunk)
		}
		firstChunk, err := a.newChunk(a.chunkSize)
		if err != nil {
			panic(err)
		}
		a.chunks = [][]byte{firstChunk}
		a.curStart = unsafe.Pointer(&firstChunk[0])
		a.curEnd = cap(firstChunk)
		return
	}

	a.curStart = unsafe.Pointer(&a.chunks[0][0])
	a.curEnd = cap(a.chunks[0])

	total := 0
	keepIndex := len(a.chunks)
	for i, chunk := range a.chunks {
		if cap(chunk) > a.maxRetain-total {
			keepIndex = i
			break
		}
		total += cap(chunk)
	}

	if keepIndex < len(a.chunks) {
		// Free trimmed chunks for off-heap arenas.
		for _, chunk := range a.chunks[keepIndex:] {
			a.freeChunk(chunk)
		}
		a.chunks = a.chunks[:keepIndex]
	}
}

// AllocString copies string bytes into arena. / AllocString копирует байты строки внутрь арены.
func (a *Arena) AllocString(s string) string {
	length := len(s)
	if length == 0 {
		return ""
	}

	ptr := a.allocRaw(length, 1)
	buf := unsafe.Slice((*byte)(ptr), length)
	copy(buf, s)
	return unsafe.String((*byte)(ptr), length)
}

// AllocBytesToString copies []byte into arena and returns string. / AllocBytesToString копирует []byte в арену и возвращает как string.
func (a *Arena) AllocBytesToString(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	tmp := unsafe.String(unsafe.SliceData(b), len(b))
	return a.AllocString(tmp)
}

// AllocBytes reserves n bytes in the arena and returns them as a []byte.
// The returned slice is valid until the next Reset or pool.Put call.
//
// WARNING: Reset does NOT zero memory. The slice may contain residual data
// from previous allocations. Zero it yourself if the content is security-sensitive
// (e.g. passwords, PII) before passing it outside the request scope.
//
// Panics if n < 0. Returns nil for n == 0.
func (a *Arena) AllocBytes(n int) []byte {
	if n < 0 {
		panic("arena: AllocBytes called with negative size")
	}
	if n == 0 {
		return nil
	}
	return a.allocBytes(n)
}

func (a *Arena) allocBytes(size int) []byte {
	ptr := a.allocRaw(size, 1)
	if ptr == nil {
		return nil
	}
	return unsafe.Slice((*byte)(ptr), size)
}

func alignPadding(base unsafe.Pointer, offset int, align int) int {
	addr := uintptr(base) + uintptr(offset)
	return int((-addr) & uintptr(align-1))
}

func (a *Arena) allocRaw(size int, align int) unsafe.Pointer {
	if size <= 0 {
		return nil
	}
	if align <= 0 {
		align = 1
	}

	// align from unsafe.Alignof is power-of-two, so bit trick is safe.
	// Compute padding from the real address so even tiny chunks with
	// sub-align base addresses yield properly aligned pointers.
	// Вычисляем выравнивание по реальному адресу (curStart + offset), чтобы
	// даже маленькие чанки с невыровненной базой давали корректный указатель.
	padding := alignPadding(a.curStart, a.offset, align)
	rem := a.curEnd - a.offset
	if padding > rem || size > rem-padding {
		return a.growAndAlloc(size, align)
	}
	ptr := unsafe.Add(a.curStart, a.offset+padding)
	a.offset += padding + size
	return ptr
}

//go:noinline
func (a *Arena) growAndAlloc(size int, align int) unsafe.Pointer {
	if a.chunkIndex+1 < len(a.chunks) {
		nextChunk := a.chunks[a.chunkIndex+1]
		nextStart := unsafe.Pointer(&nextChunk[0])
		pad := alignPadding(nextStart, 0, align)
		if pad <= cap(nextChunk) && size <= cap(nextChunk)-pad {
			a.chunkIndex++
			a.curStart = nextStart
			a.curEnd = cap(nextChunk)
			a.offset = pad + size
			return unsafe.Add(nextStart, pad)
		}
	}

	newSize := a.chunkSize
	if size > newSize {
		newSize = size
	}
	newChunk, err := a.newChunk(newSize)
	if err != nil {
		panic(err)
	}
	newStart := unsafe.Pointer(&newChunk[0])
	pad := alignPadding(newStart, 0, align)
	// If a tiny allocator returned a chunk whose base address is not aligned
	// to `align`, retry with extra room so pad+size always fits.
	// Если аллокатор вернул маленький чанк с невыровненной базой,
	// перевыделяем с запасом (align-1), чтобы pad+size гарантированно поместился.
	if pad > cap(newChunk) || size > cap(newChunk)-pad {
		a.freeChunk(newChunk)
		if size > math.MaxInt-(align-1) {
			panic("arena: allocation size overflow")
		}
		newChunk, err = a.newChunk(size + align - 1)
		if err != nil {
			panic(err)
		}
		newStart = unsafe.Pointer(&newChunk[0])
		pad = alignPadding(newStart, 0, align)
	}

	a.chunks = append(a.chunks, newChunk)
	// Point chunkIndex to the newly appended chunk (not chunkIndex++), because
	// existing chunks between chunkIndex and the end may have been skipped.
	// Указываем chunkIndex на только что добавленный чанк (а не chunkIndex++),
	// так как промежуточные чанки после Reset могли быть пропущены.
	a.chunkIndex = len(a.chunks) - 1
	a.curStart = newStart
	a.curEnd = cap(newChunk)
	a.offset = pad + size
	return unsafe.Add(newStart, pad)
}

// New allocates object of type T inside arena. / New выделяет объект типа T внутри арены.
func New[T any](a *Arena) *T {
	size := int(unsafe.Sizeof(*new(T)))
	if size == 0 {
		var zero T
		return &zero
	}

	align := int(unsafe.Alignof(*new(T)))
	ptr := a.allocRaw(size, align)
	return (*T)(ptr)
}

func (a *Arena) UsedBytes() int {
	total := 0
	for i := 0; i < a.chunkIndex; i++ {
		total += cap(a.chunks[i])
	}
	total += a.offset
	return total
}
