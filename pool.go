package arena

import (
	"sync"
	"sync/atomic"
)

type PoolMetrics struct {
	TotalCapacityBytes atomic.Uint64
	_                  [56]byte // Protect against False Sharing
	ActiveArenas       atomic.Int64
	_                  [56]byte
	GetCount           atomic.Uint64
	_                  [56]byte
	TotalUsedBytes     atomic.Uint64
	_                  [56]byte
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
	offHeap      bool
	offHeapMu    sync.Mutex
	offHeapItems []*Arena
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
		p.Metrics.TotalCapacityBytes.Add(uint64(chunkSize))
		return NewArena(p.chunkSize, p.maxRetained)
	}
	return p
}

// NewArenaPoolOffHeap creates a pool whose arenas allocate memory directly from
// the OS (invisible to GC). Uses a mutex-based pool internally so that arenas
// are never silently discarded without freeing their OS memory.
//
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
		chunkSize:   chunkSize,
		maxRetained: maxRetained,
		offHeap:     true,
	}
}

// Get returns an arena from the pool. / Get возвращает арену из пула.
func (p *ArenaPool) Get() *Arena {
	p.Metrics.GetCount.Add(1)
	p.Metrics.ActiveArenas.Add(1)
	if p.offHeap {
		return p.offHeapGet()
	}
	return p.pool.Get().(*Arena)
}

func (p *ArenaPool) offHeapGet() *Arena {
	p.offHeapMu.Lock()
	n := len(p.offHeapItems)
	if n > 0 {
		a := p.offHeapItems[n-1]
		p.offHeapItems = p.offHeapItems[:n-1]
		p.offHeapMu.Unlock()
		return a
	}
	p.offHeapMu.Unlock()

	a, err := NewArenaOffHeap(p.chunkSize, p.maxRetained)
	if err != nil {
		panic("arena: off-heap pool allocation failed: " + err.Error())
	}
	p.Metrics.TotalCapacityBytes.Add(uint64(p.chunkSize))
	return a
}

// Put returns an arena to the pool. / Put возвращает арену в пул.
func (p *ArenaPool) Put(a *Arena) {
	if a == nil {
		return
	}
	used := uint64(a.UsedBytes())
	p.Metrics.TotalUsedBytes.Add(used)
	p.Metrics.ActiveArenas.Add(-1)
	a.Reset()
	if p.offHeap {
		p.offHeapMu.Lock()
		p.offHeapItems = append(p.offHeapItems, a)
		p.offHeapMu.Unlock()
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
	items := p.offHeapItems
	p.offHeapItems = nil
	p.offHeapMu.Unlock()

	var firstErr error
	for _, a := range items {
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
