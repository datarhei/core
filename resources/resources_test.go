package resources

import (
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/datarhei/core/v16/internal/mock/psutil"
	"github.com/datarhei/core/v16/log"
	psutilpkg "github.com/datarhei/core/v16/resources/psutil"

	"github.com/stretchr/testify/require"
)

func TestConfigNoLimits(t *testing.T) {
	_, err := New(Config{
		PSUtil: psutil.New(0),
	})
	require.NoError(t, err)
}

func TestConfigWrongLimits(t *testing.T) {
	_, err := New(Config{
		MaxCPU:    102,
		MaxMemory: 573,
		PSUtil:    psutil.New(0),
	})
	require.Error(t, err)

	_, err = New(Config{
		MaxCPU:       0,
		MaxMemory:    0,
		MaxGPU:       101,
		MaxGPUMemory: 103,
		PSUtil:       psutil.New(0),
	})
	require.NoError(t, err)

	_, err = New(Config{
		MaxCPU:       0,
		MaxMemory:    0,
		MaxGPU:       101,
		MaxGPUMemory: 103,
		PSUtil:       psutil.New(1),
	})
	require.Error(t, err)
}

func TestMemoryLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			MaxCPU:    100,
			MaxMemory: 150. / 200. * 100,
			PSUtil:    psutil.New(0),
			Logger:    nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := false

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, limit, _ = r.ShouldLimit()
					if limit {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.True(t, limit)

		_, err = r.Request(Request{CPU: 5, Memory: 10})
		require.Error(t, err)

		r.Cancel()
	})
}

func TestMemoryUnlimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		util := psutil.New(0)

		r, err := New(Config{
			MaxCPU:    100,
			MaxMemory: 150. / 200. * 100,
			PSUtil:    util,
			Logger:    nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := false

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, limit, _ = r.ShouldLimit()
					if limit {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.True(t, limit)

		_, limit, _ = r.ShouldLimit()
		require.True(t, limit)

		util.Lock.Lock()
		util.MemInfo.Used = 140
		util.Lock.Unlock()

		wg.Add(1)

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, limit, _ = r.ShouldLimit()
					if !limit {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.False(t, limit)

		r.Cancel()
	})
}

func TestCPULimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			MaxCPU:    50.,
			MaxMemory: 100,
			PSUtil:    psutil.New(0),
			Logger:    nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := false

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					limit, _, _ = r.ShouldLimit()
					if limit {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.True(t, limit)

		_, err = r.Request(Request{CPU: 5, Memory: 10})
		require.Error(t, err)

		r.Cancel()
	})
}

func TestCPUUnlimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		util := psutil.New(0)

		r, err := New(Config{
			MaxCPU:    50.,
			MaxMemory: 100,
			PSUtil:    util,
			Logger:    nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := false

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					limit, _, _ = r.ShouldLimit()
					if limit {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.True(t, limit)

		limit, _, _ = r.ShouldLimit()
		require.True(t, limit)

		util.Lock.Lock()
		util.CPUInfo.User = 20
		util.Lock.Unlock()

		wg.Add(1)

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					limit, _, _ = r.ShouldLimit()
					if !limit {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.False(t, limit)

		r.Cancel()
	})
}

func TestGPULimitMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			MaxCPU:       100,
			MaxMemory:    100,
			MaxGPU:       100,
			MaxGPUMemory: 20,
			PSUtil:       psutil.New(2),
			Logger:       nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := []bool{}

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, _, limit = r.ShouldLimit()
					if slices.Contains(limit, true) {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.Contains(t, limit, true)

		_, err = r.Request(Request{CPU: 5, Memory: 10, GPUUsage: 10, GPUMemory: 10})
		require.Error(t, err)

		r.Cancel()
	})
}

func TestGPUUnlimitMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		util := psutil.New(2)

		r, err := New(Config{
			MaxCPU:       100,
			MaxMemory:    100,
			MaxGPU:       100,
			MaxGPUMemory: 20,
			PSUtil:       util,
			Logger:       nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := []bool{}

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, _, limit = r.ShouldLimit()
					if slices.Contains(limit, true) {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.Contains(t, limit, true)

		util.Lock.Lock()
		util.GPUInfo[0].MemoryUsed = 10
		util.GPUInfo[1].MemoryUsed = 10
		util.Lock.Unlock()

		wg.Add(1)

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, _, limit = r.ShouldLimit()
					if !slices.Contains(limit, true) {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.NotContains(t, limit, true)

		r.Cancel()
	})
}

func TestGPULimitMemorySome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			MaxCPU:       100,
			MaxMemory:    100,
			MaxGPU:       100,
			MaxGPUMemory: 14. / 24. * 100.,
			PSUtil:       psutil.New(4),
			Logger:       nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := []bool{}

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, _, limit = r.ShouldLimit()
					if slices.Contains(limit, true) {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.Equal(t, []bool{false, false, true, true}, limit)

		_, err = r.Request(Request{CPU: 5, Memory: 10, GPUUsage: 10, GPUMemory: 10})
		require.NoError(t, err)

		r.Cancel()
	})
}

func TestGPULimitUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, err := New(Config{
			MaxCPU:       100,
			MaxMemory:    100,
			MaxGPU:       40,
			MaxGPUMemory: 100,
			PSUtil:       psutil.New(3),
			Logger:       nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := []bool{}

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, _, limit = r.ShouldLimit()
					if slices.Contains(limit, true) {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.Equal(t, []bool{true, false, false}, limit)

		_, err = r.Request(Request{CPU: 5, Memory: 10, GPUUsage: 10, GPUMemory: 10})
		require.Error(t, err)

		_, err = r.Request(Request{CPU: 5, Memory: 10, GPUEncoder: 10, GPUMemory: 10})
		require.NoError(t, err)

		r.Cancel()
	})
}

func TestGPUUnlimitUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		util := psutil.New(3)

		r, err := New(Config{
			MaxCPU:       100,
			MaxMemory:    100,
			MaxGPU:       40,
			MaxGPUMemory: 100,
			PSUtil:       util,
			Logger:       nil,
		})
		require.NoError(t, err)

		// Stop the observer also if the test fails, otherwise the goroutine remains in the bubble
		defer r.Cancel()

		wg := sync.WaitGroup{}
		wg.Add(1)

		limit := []bool{}

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, _, limit = r.ShouldLimit()
					if slices.Contains(limit, true) {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.Equal(t, []bool{true, false, false}, limit)

		util.Lock.Lock()
		util.GPUInfo[0].Usage = 30
		util.GPUInfo[0].Encoder = 30
		util.GPUInfo[0].Decoder = 30
		util.Lock.Unlock()

		wg.Add(1)

		go func() {
			defer func() {
				wg.Done()
			}()

			timer := time.NewTimer(10 * time.Second)
			defer timer.Stop()

			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()

			for {
				select {
				case <-ticker.C:
					_, _, limit = r.ShouldLimit()
					if !slices.Contains(limit, true) {
						return
					}
				case <-timer.C:
					return
				}
			}
		}()

		wg.Wait()

		require.Equal(t, []bool{false, false, false}, limit)

		r.Cancel()
	})
}

func TestRequestCPU(t *testing.T) {
	r, err := New(Config{
		MaxCPU: 70.,
		PSUtil: psutil.New(0),
	})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 0, Memory: 0})
	require.Error(t, err)

	_, err = r.Request(Request{CPU: 5, Memory: 10})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 30, Memory: 10})
	require.Error(t, err)
}

func TestRequestMemory(t *testing.T) {
	r, err := New(Config{
		MaxMemory: 170. / 200. * 100,
		PSUtil:    psutil.New(0),
	})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 5, Memory: 0})
	require.Error(t, err)

	_, err = r.Request(Request{CPU: 5, Memory: 10})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 50, Memory: 20})
	require.Error(t, err)
}

func TestRequestNoGPU(t *testing.T) {
	r, err := New(Config{
		MaxCPU:    100,
		MaxMemory: 100,
		PSUtil:    psutil.New(0),
	})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 30, GPUMemory: 10})
	require.Error(t, err)
}

func TestRequestInvalidGPURequest(t *testing.T) {
	r, err := New(Config{
		MaxCPU:    100,
		MaxMemory: 100,
		PSUtil:    psutil.New(1),
	})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 30, GPUMemory: 0})
	require.Error(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUUsage: -1, GPUEncoder: 30, GPUMemory: 0})
	require.Error(t, err)
}

func TestRequestGPULimitsOneGPU(t *testing.T) {
	r, err := New(Config{
		MaxCPU:       100,
		MaxMemory:    100,
		MaxGPU:       50,
		MaxGPUMemory: 60,
		PSUtil:       psutil.New(1),
	})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUUsage: 50, GPUMemory: 10})
	require.Error(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 50, GPUMemory: 10})
	require.Error(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUDecoder: 50, GPUMemory: 10})
	require.Error(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 10, GPUMemory: 5 * 1024 * 1024 * 1024})
	require.Error(t, err)

	res, err := r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 10, GPUMemory: 10})
	require.NoError(t, err)
	require.Equal(t, 0, res.GPU)
}

func TestRequestGPULimitsMoreGPU(t *testing.T) {
	r, err := New(Config{
		MaxCPU:       100,
		MaxMemory:    100,
		MaxGPU:       60,
		MaxGPUMemory: 60,
		PSUtil:       psutil.New(3),
	})
	require.NoError(t, err)

	_, err = r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 50, GPUMemory: 10})
	require.Error(t, err)

	res, err := r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 10, GPUMemory: 10})
	require.NoError(t, err)
	require.Equal(t, 2, res.GPU)

	res, err = r.Request(Request{CPU: 10, Memory: 10, GPUEncoder: 30, GPUMemory: 10})
	require.NoError(t, err)
	require.Equal(t, 2, res.GPU)
}

func TestHasLimits(t *testing.T) {
	r, err := New(Config{
		MaxCPU:    70.,
		MaxMemory: 170. / 200. * 100,
		PSUtil:    psutil.New(0),
		Logger:    nil,
	})
	require.NoError(t, err)

	require.True(t, r.HasLimits())

	r, err = New(Config{
		MaxCPU:    100,
		MaxMemory: 100,
		PSUtil:    psutil.New(0),
		Logger:    nil,
	})
	require.NoError(t, err)

	require.True(t, r.HasLimits())

	r, err = New(Config{
		MaxCPU:    0,
		MaxMemory: 0,
		PSUtil:    psutil.New(0),
		Logger:    nil,
	})
	require.NoError(t, err)

	require.False(t, r.HasLimits())

	r, err = New(Config{
		MaxCPU:    0,
		MaxMemory: 0,
		MaxGPU:    10,
		PSUtil:    psutil.New(1),
		Logger:    nil,
	})
	require.NoError(t, err)

	require.True(t, r.HasLimits())

	r, err = New(Config{
		MaxCPU:    0,
		MaxMemory: 0,
		MaxGPU:    10,
		PSUtil:    psutil.New(0),
		Logger:    nil,
	})
	require.NoError(t, err)

	require.False(t, r.HasLimits())
}

func TestInfo(t *testing.T) {
	r, err := New(Config{
		MaxCPU:       90,
		MaxMemory:    90,
		MaxGPU:       11,
		MaxGPUMemory: 50,
		PSUtil:       psutil.New(2),
	})
	require.NoError(t, err)

	info := r.Info()

	require.Equal(t, Info{
		Mem: MemoryInfo{
			Total:      200,
			Available:  40,
			Used:       160,
			Limit:      180,
			Core:       42,
			Throttling: false,
			Error:      nil,
		},
		CPU: CPUInfo{
			NCPU:       2,
			System:     10,
			User:       50,
			Idle:       35,
			Other:      5,
			Limit:      90,
			Core:       6,
			Throttling: false,
			Error:      nil,
		},
		GPU: GPUInfo{
			NGPU: 2,
			GPU: []GPUInfoStat{{
				Index:           0,
				ID:              "00000000:01:00.0",
				Name:            "L4",
				MemoryTotal:     24 * 1024 * 1024 * 1024,
				MemoryUsed:      12 * 1024 * 1024 * 1024,
				MemoryAvailable: 12 * 1024 * 1024 * 1024,
				MemoryLimit:     12 * 1024 * 1024 * 1024,
				Usage:           45,
				Encoder:         40,
				Decoder:         47,
				UsageLimit:      11,
			}, {
				Index:           1,
				ID:              "00000000:01:00.0",
				Name:            "L4",
				MemoryTotal:     24 * 1024 * 1024 * 1024,
				MemoryUsed:      13 * 1024 * 1024 * 1024,
				MemoryAvailable: 11 * 1024 * 1024 * 1024,
				MemoryLimit:     12 * 1024 * 1024 * 1024,
				Usage:           40,
				Encoder:         30,
				Decoder:         44,
				UsageLimit:      11,
			}},
			Error: nil,
		},
	}, info)
}

// failingPSUtil is a psutil whose readings of the CPU and memory usage can fail, and whose CPU
// times may not be available.
type failingPSUtil struct {
	*psutil.MockPSUtil

	fail        atomic.Bool
	unavailable bool
}

func (u *failingPSUtil) CPU() (*psutilpkg.CPUInfo, error) {
	if u.fail.Load() {
		return nil, errors.New("no readings of the CPU times available")
	}

	return u.MockPSUtil.CPU()
}

func (u *failingPSUtil) Memory() (*psutilpkg.MemoryInfo, error) {
	if u.fail.Load() {
		return nil, errors.New("no memory")
	}

	return u.MockPSUtil.Memory()
}

func (u *failingPSUtil) CPUTimesAvailable() bool {
	return !u.unavailable
}

// Info doesn't crash if the usage can't be determined, it has the errors instead.
func TestInfoWithFailedReadings(t *testing.T) {
	util := &failingPSUtil{MockPSUtil: psutil.New(0)}

	r, err := New(Config{
		MaxCPU:    100,
		MaxMemory: 100,
		PSUtil:    util,
	})
	require.NoError(t, err)
	defer r.Cancel()

	util.fail.Store(true)

	info := r.Info()

	require.Error(t, info.CPU.Error)
	require.Equal(t, float64(100), info.CPU.Idle)
	require.Zero(t, info.CPU.User+info.CPU.System+info.CPU.Other)

	require.Error(t, info.Mem.Error)
	require.Zero(t, info.Mem.Total)
}

// If the CPU times aren't available on the platform, a warning is logged when the resources are
// created.
func TestCPUTimesUnavailable(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		buffer := log.NewBufferWriter(log.Lwarn, 10)

		r, err := New(Config{
			PSUtil: &failingPSUtil{MockPSUtil: psutil.New(0), unavailable: unavailable},
			Logger: log.New("").WithOutput(buffer),
		})
		require.NoError(t, err)

		warnings := []string{}
		for _, e := range buffer.Events() {
			warnings = append(warnings, e.Message)
		}

		if unavailable {
			require.Contains(t, warnings, "The CPU usage of the system can't be determined on this platform, it's reported as 0% and the CPU limit isn't enforced")
		} else {
			require.Empty(t, warnings)
		}

		r.Cancel()
	}
}
