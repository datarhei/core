package psutil

import (
	"context"
	"sync"
	"time"

	"github.com/datarhei/core/v16/resources/psutil/gpu"
	psprocess "github.com/shirou/gopsutil/v3/process"
)

type Process interface {
	// CPU returns the current CPU load for this process only. The values
	// are normed to the range of 0 to 100.
	CPU() (*CPUInfo, error)

	// Memory returns the current memory usage in bytes of this process only.
	Memory() (uint64, error)

	// GPU returns the current GPU memory in bytes and usage in percent (0-100) of this process only.
	GPU() (*GPUInfo, error)

	// Cancel will stop collecting CPU and memory data for this process.
	Cancel()

	// Suspend will send SIGSTOP to the process.
	Suspend() error

	// Resume will send SIGCONT to the process.
	Resume() error
}

type process struct {
	pid       int32
	hasCgroup bool
	cpuLimit  uint64
	ncpu      float64
	proc      *psprocess.Process
	children  bool
	procfs    Procfs

	// readCPUTimes reads the CPU times of the process with the given pid. It can be replaced
	// for testing.
	readCPUTimes func(pid int32) (*cpuTimesStat, error)

	stopTicker context.CancelFunc

	lock             sync.RWMutex
	statCurrent      cpuTimesStat
	statCurrentTime  time.Time
	statPrevious     cpuTimesStat
	statPreviousTime time.Time
	nTicks           uint64
	memRSS           uint64

	gpu gpu.GPU
}

func (u *util) Process(pid int32, children bool) (Process, error) {
	p := &process{
		pid:       pid,
		hasCgroup: u.hasCgroup,
		cpuLimit:  u.cpuLimit,
		ncpu:      u.ncpu,
		gpu:       u.gpu,
		children:  children,
		procfs:    u.procfs,

		readCPUTimes: cpuTimes,
	}

	proc, err := psprocess.NewProcess(pid)
	if err != nil {
		return nil, err
	}

	p.proc = proc

	ctx, cancel := context.WithCancel(context.Background())
	p.stopTicker = cancel
	go p.tickCPU(ctx, time.Second)
	go p.tickMemory(ctx, time.Second)

	return p, nil
}

func (p *process) tickCPU(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.updateCPU(interval / 2)
		}
	}
}

// updateCPU reads the CPU times of the process. The time of the reading is taken when the CPU
// times are read, and not from the ticker: if the reading is late, the time of the ticker
// would be too early, and the CPU time of a longer period would be attributed to a shorter one.
// A failed reading is skipped, such that the previous readings stay valid. A reading that would
// follow the previous one by less than minDistance is skipped as well: after a late reading, the
// ticker delivers the next tick immediately, and the CPU usage over such a short period is not
// accurate.
func (p *process) updateCPU(minDistance time.Duration) {
	p.lock.RLock()
	previous := p.statCurrentTime
	p.lock.RUnlock()

	if !previous.IsZero() && time.Since(previous) < minDistance {
		return
	}

	stat, err := p.collectCPU()
	if err != nil {
		return
	}

	p.lock.Lock()
	p.statPrevious, p.statCurrent = p.statCurrent, stat
	p.statPreviousTime, p.statCurrentTime = p.statCurrentTime, stat.time
	p.nTicks++
	p.lock.Unlock()
}

func (p *process) collectCPU() (cpuTimesStat, error) {
	stat, err := p.readCPUTimes(p.pid)
	if err != nil {
		return cpuTimesStat{}, err
	}

	if p.children {
		cstat := p.collectCPUFromChildren(p.proc)

		stat.total += cstat.total
		stat.system += cstat.system
		stat.user += cstat.user
		stat.idle += cstat.idle
		stat.other += cstat.other
	}

	return *stat, nil
}

func (p *process) collectCPUFromChildren(proc *psprocess.Process) *cpuTimesStat {
	stat := cpuTimesStat{}

	children := p.procfs.AllChildren(proc.Pid)

	for _, pid := range children {
		cstat, err := p.readCPUTimes(pid)
		if err != nil {
			continue
		}

		stat.total += cstat.total
		stat.system += cstat.system
		stat.user += cstat.user
		stat.idle += cstat.idle
		stat.other += cstat.other
	}

	return &stat
}

func (p *process) tickMemory(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rss := p.collectMemory()

			p.lock.Lock()
			p.memRSS = rss
			p.lock.Unlock()
		}
	}
}

func (p *process) collectMemory() uint64 {
	info, err := p.proc.MemoryInfo()
	if err != nil {
		return 0
	}

	rss := info.RSS

	if p.children {
		rss += p.collectMemoryFromChildren(p.proc)
	}

	return rss
}

func (p *process) collectMemoryFromChildren(proc *psprocess.Process) uint64 {
	children := p.procfs.AllChildren(proc.Pid)

	rss := uint64(0)

	for _, pid := range children {
		child, err := psprocess.NewProcess(pid)
		if err != nil {
			continue
		}

		info, err := child.MemoryInfo()
		if err != nil {
			continue
		}

		rss += info.RSS
	}

	return rss
}

func (p *process) Cancel() {
	p.stopTicker()
}

func (p *process) Suspend() error {
	return p.proc.Suspend()
}

func (p *process) Resume() error {
	return p.proc.Resume()
}

func (p *process) CPU() (*CPUInfo, error) {
	var diff float64

	p.lock.RLock()
	defer p.lock.RUnlock()

	s := &CPUInfo{
		System: 0,
		User:   0,
		Idle:   0,
		Other:  0,
	}

	if p.nTicks < 2 {
		return s, nil
	}

	if p.hasCgroup && p.cpuLimit > 0 {
		diff = float64(p.cpuLimit) * (p.statCurrentTime.Sub(p.statPreviousTime)).Seconds() / 1e9
	} else {
		diff = p.statCurrentTime.Sub(p.statPreviousTime).Seconds() * p.ncpu
	}

	if diff <= 0 {
		return s, nil
	}

	s.System = 100 * (p.statCurrent.system - p.statPrevious.system) / diff
	s.User = 100 * (p.statCurrent.user - p.statPrevious.user) / diff
	s.Idle = 100 * (p.statCurrent.idle - p.statPrevious.idle) / diff
	s.Other = 100 * (p.statCurrent.other - p.statPrevious.other) / diff

	return s, nil
}

func (p *process) Memory() (uint64, error) {
	p.lock.RLock()
	defer p.lock.RUnlock()

	return p.memRSS, nil
}

func (p *process) GPU() (*GPUInfo, error) {
	info := &GPUInfo{
		Index: -1,
	}

	proc, err := p.gpu.Process(p.pid)
	if err != nil {
		return info, nil
	}

	info.Index = proc.Index
	info.MemoryUsed = proc.Memory
	info.Usage = proc.Usage
	info.Encoder = proc.Encoder
	info.Decoder = proc.Decoder

	return info, nil
}
