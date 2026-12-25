package arena

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
)

type PoolMetrics struct {
	// TotalCapacityBytes tracks pooled/active arena capacity accounted by the pool.
	// Note: for on-heap pools backed by sync.Pool, GC evictions are not observable
	// by ArenaPool; for off-heap pools, TotalCapacityBytes is exact.
	TotalCapacityBytes atomic.Uint64
	_                  [56]byte // Separate hot atomic counters across cache lines (base alignment is runtime-managed).
	ActiveArenas       atomic.Int64
	_                  [56]byte
	GetCount           atomic.Uint64
	_                  [56]byte
	TotalUsedBytes     atomic.Uint64
}

// PoolMetricsSnapshot is a plain copy of metrics values. / PoolMetricsSnapshot — снепшот значений метрик.
type PoolMetricsSnapshot struct {
	TotalCapacityBytes uint64
	ActiveArenas       int64
	GetCount           uint64
	TotalUsedBytes     uint64
}

// ArenaPool stores and reuses arenas. / ArenaPool хранит и переиспользует арены.
type ArenaPool struct {
	pool        sync.Pool
	chunkSize   int
	maxRetained int
	Metrics     PoolMetrics

	// off-heap pool: sync.Pool cannot be used because it may silently discard
	// arenas without giving us a chance to call sysFree.
	// off-heap пул на mutex: sync.Pool не подходит, так как может сбросить арену без вызова sysFree.
	offHeap        bool
	closed         bool
	maxOffHeapIdle int
	offHeapMu      sync.Mutex
	offHeapItems   []*Arena
}

func defaultMaxOffHeapIdle() int {
	n := runtime.GOMAXPROCS(0) * 4
	if n < 64 {
		return 64
	}
	return n
}

// NewArenaPool creates an arena pool. / NewArenaPool создает пул арен.
func NewArenaPool(chunkSize int, maxRetained int) *ArenaPool {
	if chunkSize <= 0 {
		panic("ArenaPool chunk size must be positive")
	}
	if maxRetained <= 0 {
		maxRetained = defaultMaxRetained(chunkSize)
	}

	p := &ArenaPool{
		chunkSize:   chunkSize,
		maxRetained: maxRetained,
	}
	p.pool.New = func() any {
		a := NewArena(p.chunkSize, p.maxRetained)
		p.Metrics.TotalCapacityBytes.Add(uint64(a.poolCap))
		return a
	}
	return p
}

// NewArenaPoolOffHeap creates a pool whose arenas allocate memory directly from
// the OS (invisible to GC). Uses a mutex-based pool internally so that arenas
// are never silently discarded without freeing their OS memory.
//
// Idle pooled arenas are capped by default (use SetMaxIdleArenas to tune) so
// transient concurrency spikes release excess OS memory back to the OS.
// Call Close() on the pool when it is no longer needed.
//
// NewArenaPoolOffHeap создает пул, чьи арены используют off-heap аллокацию.
// Необходимо вызвать Close() по завершении работы с пулом.
func NewArenaPoolOffHeap(chunkSize int, maxRetained int) *ArenaPool {
	if chunkSize <= 0 {
		panic("ArenaPool chunk size must be positive")
	}
	if maxRetained <= 0 {
		maxRetained = defaultMaxRetained(chunkSize)
	}
	return &ArenaPool{
		chunkSize:      chunkSize,
		maxRetained:    maxRetained,
		offHeap:        true,
		maxOffHeapIdle: defaultMaxOffHeapIdle(),
	}
}

// SetMaxIdleArenas configures the maximum number of idle off-heap arenas kept
// in the pool (0 disables pooling and frees immediately on Put).
// No-op for on-heap pools (managed by sync.Pool).
//
// SetMaxIdleArenas задает максимум свободных off-heap арен в пуле.
func (p *ArenaPool) SetMaxIdleArenas(n int) {
	if n < 0 {
		panic("arena: max idle arenas must be non-negative")
	}
	if !p.offHeap {
		return
	}
	p.offHeapMu.Lock()
	p.maxOffHeapIdle = n
	var toClose []*Arena
	if len(p.offHeapItems) > n {
		toClose = append(toClose, p.offHeapItems[n:]...)
		p.offHeapItems = p.offHeapItems[:n]
	}
	p.offHeapMu.Unlock()

	for _, a := range toClose {
		p.adjustCapacity(a.poolCap, 0)
		a.poolCap = 0
		_ = a.Close()
	}
}

// Get returns an arena from the pool. Panics if an off-heap allocation fails;
// use TryGet if you need explicit error handling.
// Get возвращает арену из пула (паникует при ошибке ОС в off-heap режиме).
func (p *ArenaPool) Get() *Arena {
	a, err := p.TryGet()
	if err != nil {
		panic(err)
	}
	return a
}

// TryGet returns an arena from the pool or an error if off-heap OS allocation fails
// or the pool is already closed.
// TryGet возвращает арену из пула или ошибку при сбое аллокации / закрытом пуле.
func (p *ArenaPool) TryGet() (*Arena, error) {
	var (
		a   *Arena
		err error
	)
	if p.offHeap {
		a, err = p.offHeapGet()
		if err != nil {
			return nil, err
		}
	} else {
		a = p.pool.Get().(*Arena)
	}
	p.Metrics.GetCount.Add(1)
	p.Metrics.ActiveArenas.Add(1)
	return a, nil
}

func (p *ArenaPool) offHeapGet() (*Arena, error) {
	p.offHeapMu.Lock()
	if p.closed {
		p.offHeapMu.Unlock()
		return nil, errors.New("arena: pool is closed")
	}
	n := len(p.offHeapItems)
	if n > 0 {
		a := p.offHeapItems[n-1]
		p.offHeapItems = p.offHeapItems[:n-1]
		p.offHeapMu.Unlock()
		return a, nil
	}
	p.offHeapMu.Unlock()

	a, err := NewArenaOffHeap(p.chunkSize, p.maxRetained)
	if err != nil {
		return nil, fmt.Errorf("arena: off-heap pool allocation failed: %w", err)
	}
	p.Metrics.TotalCapacityBytes.Add(uint64(a.poolCap))
	return a, nil
}

func (p *ArenaPool) adjustCapacity(oldCap, newCap int) {
	if newCap > oldCap {
		p.Metrics.TotalCapacityBytes.Add(uint64(newCap - oldCap))
	} else if oldCap > newCap {
		p.Metrics.TotalCapacityBytes.Add(^uint64(oldCap - newCap - 1))
	}
}

// Put returns an arena to the pool. / Put возвращает арену в пул.
func (p *ArenaPool) Put(a *Arena) {
	if a == nil {
		return
	}
	if a.offHeap != p.offHeap {
		panic("arena: ArenaPool.Put received arena with mismatched off-heap mode")
	}
	if a.closed {
		p.Metrics.ActiveArenas.Add(-1)
		p.adjustCapacity(a.poolCap, 0)
		a.poolCap = 0
		return
	}

	used := uint64(a.UsedBytes())
	p.Metrics.TotalUsedBytes.Add(used)
	p.Metrics.ActiveArenas.Add(-1)
	a.Reset()
	newCap := a.capacityBytes()
	p.adjustCapacity(a.poolCap, newCap)
	a.poolCap = newCap

	if p.offHeap {
		p.offHeapMu.Lock()
		if !p.closed && len(p.offHeapItems) < p.maxOffHeapIdle {
			p.offHeapItems = append(p.offHeapItems, a)
			p.offHeapMu.Unlock()
			return
		}
		p.offHeapMu.Unlock()

		p.adjustCapacity(a.poolCap, 0)
		a.poolCap = 0
		_ = a.Close()
		return
	}
	p.pool.Put(a)
}

// Close drains the off-heap pool and releases all OS memory.
// It is a no-op for regular (on-heap) pools.
// Returns the first error encountered while freeing; remaining chunks are
// still freed even if an error occurs.
//
// WARNING: do not call Close while any arenas from this pool are still in use.
//
// Close освобождает всю память ОС, удерживаемую off-heap пулом.
func (p *ArenaPool) Close() error {
	if !p.offHeap {
		return nil
	}
	p.offHeapMu.Lock()
	p.closed = true
	items := p.offHeapItems
	p.offHeapItems = nil
	p.offHeapMu.Unlock()

	var firstErr error
	for _, a := range items {
		p.adjustCapacity(a.poolCap, 0)
		a.poolCap = 0
		if err := a.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// MetricsSnapshot returns a copy of current metrics values (atomic-safe read).
// MetricsSnapshot возвращает копию текущих значений метрик (без гонок и блокировок).
func (p *ArenaPool) MetricsSnapshot() PoolMetricsSnapshot {
	return PoolMetricsSnapshot{
		TotalCapacityBytes: p.Metrics.TotalCapacityBytes.Load(),
		ActiveArenas:       p.Metrics.ActiveArenas.Load(),
		GetCount:           p.Metrics.GetCount.Load(),
		TotalUsedBytes:     p.Metrics.TotalUsedBytes.Load(),
	}
}
