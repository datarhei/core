package mem

// Based on github.com/valyala/bytebufferpool

import (
	"sort"
	"sync"
	"sync/atomic"
)

const (
	minBitSize = 6 // 2**6=64 is a CPU cache line size
	steps      = 20

	minSize = 1 << minBitSize
	maxSize = 1 << (minBitSize + steps - 1)

	calibrateCallsThreshold = 42000
	maxPercentile           = 0.95
)

type BufferPool struct {
	calls       [steps]uint64
	calibrating atomic.Uint64

	defaultSize atomic.Uint64
	maxSize     atomic.Uint64

	alloc   atomic.Uint64
	reuse   atomic.Uint64
	recycle atomic.Uint64
	dump    atomic.Uint64

	pool sync.Pool
}

type PoolStats struct {
	Alloc   uint64
	Reuse   uint64
	Recycle uint64
	Dump    uint64

	DefaultSize uint64
	MaxSize     uint64
}

func NewBufferPool() *BufferPool {
	p := &BufferPool{
		pool: sync.Pool{},
	}

	return p
}

func (p *BufferPool) Stats() PoolStats {
	s := PoolStats{
		Alloc:       p.alloc.Load(),
		Reuse:       p.reuse.Load(),
		Recycle:     p.recycle.Load(),
		Dump:        p.dump.Load(),
		DefaultSize: p.defaultSize.Load(),
		MaxSize:     p.maxSize.Load(),
	}

	return s
}

func (p *BufferPool) Get() *Buffer {
	v := p.pool.Get()
	if v != nil {
		p.reuse.Add(1)
		return v.(*Buffer)
	}

	p.alloc.Add(1)

	return &Buffer{
		data: make([]byte, 0, p.defaultSize.Load()),
	}
}

func (p *BufferPool) Put(buf *Buffer) {
	idx := index(len(buf.data))

	if atomic.AddUint64(&p.calls[idx], 1) > calibrateCallsThreshold {
		p.calibrate()
	}

	maxSize := int(p.maxSize.Load())
	if maxSize == 0 || cap(buf.data) <= maxSize {
		buf.Reset()
		p.pool.Put(buf)

		p.recycle.Add(1)
	} else {
		p.dump.Add(1)
	}
}

func (p *BufferPool) calibrate() {
	if !p.calibrating.CompareAndSwap(0, 1) {
		return
	}

	a := make(callSizes, 0, steps)
	var callsSum uint64
	for i := range uint64(steps) {
		calls := atomic.SwapUint64(&p.calls[i], 0)
		callsSum += calls
		a = append(a, callSize{
			calls: calls,
			size:  minSize << i,
		})
	}
	sort.Sort(a)

	defaultSize := a[0].size
	maxSize := defaultSize

	maxSum := uint64(float64(callsSum) * maxPercentile)
	callsSum = 0
	for i := range steps {
		if callsSum > maxSum {
			break
		}
		callsSum += a[i].calls
		size := a[i].size
		if size > maxSize {
			maxSize = size
		}
	}

	p.defaultSize.Store(defaultSize)
	p.maxSize.Store(maxSize)

	p.calibrating.Store(0)
}

type callSize struct {
	calls uint64
	size  uint64
}

type callSizes []callSize

func (ci callSizes) Len() int {
	return len(ci)
}

func (ci callSizes) Less(i, j int) bool {
	return ci[i].calls > ci[j].calls
}

func (ci callSizes) Swap(i, j int) {
	ci[i], ci[j] = ci[j], ci[i]
}

func index(n int) int {
	n--
	n >>= minBitSize
	idx := 0
	for n > 0 {
		n >>= 1
		idx++
	}
	if idx >= steps {
		idx = steps - 1
	}
	return idx
}

var DefaultBufferPool *BufferPool

func init() {
	DefaultBufferPool = NewBufferPool()
}

func Stats() PoolStats {
	return DefaultBufferPool.Stats()
}

func Get() *Buffer {
	return DefaultBufferPool.Get()
}

func Put(buf *Buffer) {
	DefaultBufferPool.Put(buf)
}
