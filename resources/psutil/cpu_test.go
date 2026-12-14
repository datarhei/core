package psutil

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeCPU simulates CPU times of a constant load. One of the readings is late or fails.
type fakeCPU struct {
	lock  sync.Mutex
	start time.Time
	calls int

	cores    float64       // Load in cores
	unit     float64       // Unit of the CPU times per second, e.g. 1 for seconds, 1e9 for nanoseconds
	special  int           // Number of the reading that is late or fails
	delay    time.Duration // Delay of the special reading
	failure  bool          // Whether the special reading fails
	readings int           // Number of successful readings
}

func newFakeCPU(cores, unit float64, special int, delay time.Duration, failure bool) *fakeCPU {
	return &fakeCPU{
		start:   time.Now(),
		cores:   cores,
		unit:    unit,
		special: special,
		delay:   delay,
		failure: failure,
	}
}

func (f *fakeCPU) read() (*cpuTimesStat, error) {
	f.lock.Lock()
	f.calls++
	call := f.calls
	f.lock.Unlock()

	if call == f.special {
		if f.failure {
			return nil, errors.New("failed reading")
		}

		time.Sleep(f.delay)
	}

	f.lock.Lock()
	f.readings++
	f.lock.Unlock()

	// The CPU times and the time of the reading are from the same instant
	now := time.Now()
	user := f.cores * now.Sub(f.start).Seconds() * f.unit

	return &cpuTimesStat{
		time:  now,
		total: user,
		user:  user,
	}, nil
}

func (f *fakeCPU) calledSpecial() bool {
	f.lock.Lock()
	defer f.lock.Unlock()

	return f.calls > f.special
}

// observeCPU samples the CPU usage until some readings after the special reading have been done,
// and returns the minimum and maximum of the samples.
func observeCPU(t *testing.T, fake *fakeCPU, cpu func() float64, ticks func() uint64) (float64, float64) {
	min, max := -1.0, -1.0

	deadline := time.Now().Add(5 * time.Second)
	afterSpecial := 0

	for time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)

		if ticks() < 2 {
			continue
		}

		value := cpu()

		if min < 0 || value < min {
			min = value
		}

		if max < 0 || value > max {
			max = value
		}

		if fake.calledSpecial() {
			afterSpecial++
		}

		// About 3 readings after the special one
		if afterSpecial > 60 {
			return min, max
		}
	}

	require.Fail(t, "special reading not reached")

	return min, max
}

func TestProcessCPU(t *testing.T) {
	tests := map[string]struct {
		delay   time.Duration
		failure bool
	}{
		"late":   {delay: 350 * time.Millisecond},
		"failed": {failure: true},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			// The process uses 2.2 cores, the CPU times are in seconds
			fake := newFakeCPU(2.2, 1, 3, test.delay, test.failure)

			p := &process{
				ncpu: 64,
				readCPUTimes: func(pid int32) (*cpuTimesStat, error) {
					return fake.read()
				},
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			go p.tickCPU(ctx, 100*time.Millisecond)

			min, max := observeCPU(t, fake, func() float64 {
				info, err := p.CPU()
				require.NoError(t, err)

				// In cores
				return (info.User + info.System + info.Other) * p.ncpu / 100
			}, func() uint64 {
				p.lock.RLock()
				defer p.lock.RUnlock()

				return p.nTicks
			})

			require.InDelta(t, 2.2, min, 0.5, "min")
			require.InDelta(t, 2.2, max, 0.5, "max")

			if test.failure {
				// The failed reading isn't counted
				p.lock.RLock()
				defer p.lock.RUnlock()

				fake.lock.Lock()
				defer fake.lock.Unlock()

				require.Equal(t, uint64(fake.readings), p.nTicks)
			}
		})
	}
}

func TestSystemCPUWithLimit(t *testing.T) {
	tests := map[string]struct {
		delay   time.Duration
		failure bool
	}{
		"late":   {delay: 350 * time.Millisecond},
		"failed": {failure: true},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			// The container may use 4 cores and uses 2.2 cores, the CPU times are in nanoseconds
			fake := newFakeCPU(2.2, 1e9, 3, test.delay, test.failure)

			u := &util{
				ncpu:         4,
				hasCgroup:    true,
				cpuLimit:     4e9,
				readCPUTimes: fake.read,
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			go u.tickCPU(ctx, 100*time.Millisecond)

			min, max := observeCPU(t, fake, func() float64 {
				info, err := u.CPU()
				require.NoError(t, err)

				// In cores
				return (info.User + info.System + info.Other) * u.ncpu / 100
			}, func() uint64 {
				u.lock.RLock()
				defer u.lock.RUnlock()

				return u.nTicks
			})

			require.InDelta(t, 2.2, min, 0.5, "min")
			require.InDelta(t, 2.2, max, 0.5, "max")
		})
	}
}

func TestSystemCPUWithoutReadings(t *testing.T) {
	timeout := cpuWaitTimeout
	cpuWaitTimeout = 500 * time.Millisecond
	defer func() { cpuWaitTimeout = timeout }()

	u := &util{
		ncpu: 4,
		readCPUTimes: func() (*cpuTimesStat, error) {
			return nil, errors.New("failed reading")
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go u.tickCPU(ctx, 100*time.Millisecond)

	// All readings fail: CPU doesn't wait forever
	start := time.Now()

	_, err := u.CPU()
	require.Error(t, err)
	require.Less(t, time.Since(start), 2*time.Second)
}

// If the CPU times can't be read on the platform, the CPU usage is 0 right away, without an error.
func TestSystemCPUUnavailable(t *testing.T) {
	u := &util{
		ncpu:                4,
		cpuTimesUnavailable: true,
		readCPUTimes: func() (*cpuTimesStat, error) {
			return nil, errors.New("not implemented yet")
		},
	}

	start := time.Now()

	info, err := u.CPU()
	require.NoError(t, err)
	require.Equal(t, &CPUInfo{Idle: 100}, info)
	require.Less(t, time.Since(start), 100*time.Millisecond)

	require.False(t, u.CPUTimesAvailable())
	require.True(t, (&util{}).CPUTimesAvailable())
}

// The CPU times are available, except on macOS without cgo.
func TestCPUTimesAvailable(t *testing.T) {
	u, err := New("", nil)
	require.NoError(t, err)
	defer u.Cancel()

	available := u.(*util).CPUTimesAvailable()
	require.Equal(t, cpuTimesAvailable, available)

	if runtime.GOOS != "darwin" {
		require.True(t, available)
	}
}
