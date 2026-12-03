package process

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/datarhei/core/v16/resources"

	"github.com/stretchr/testify/require"
)

type proc struct{}

func (p *proc) Info() (resources.ProcessInfo, error) {
	info := resources.ProcessInfo{
		CPU: resources.ProcessInfoCPU{
			System: 50,
			User:   0,
			Idle:   0,
			Other:  0,
		},
		Memory: 197,
		GPU: resources.ProcessInfoGPU{
			Index:      0,
			MemoryUsed: 91,
			Usage:      3,
			Encoder:    9,
			Decoder:    5,
		},
	}

	return info, nil
}

func (p *proc) Cancel()        {}
func (p *proc) Suspend() error { return nil }
func (p *proc) Resume() error  { return nil }

// limitTime starts a limiter for a process whose usage exceeds the limits, and returns how long
// it takes until the limiter reports that a limit is exceeded. It runs with the fake clock of
// synctest, such that waiting for the limiter takes no real time. The test fails if the limiter
// doesn't report within the timeout. With enable, the limits can be enabled after the start,
// e.g. for the soft mode.
func limitTime(t *testing.T, config LimiterConfig, timeout time.Duration, enable func(l Limiter)) time.Duration {
	var elapsed time.Duration

	synctest.Test(t, func(t *testing.T) {
		limited := make(chan struct{}, 1)

		// The limiter reports at every check as long as a limit is exceeded
		config.OnLimit = func(float64, uint64, float64, float64, float64, uint64) {
			select {
			case limited <- struct{}{}:
			default:
			}
		}

		l, err := NewLimiter(config)
		require.NoError(t, err)

		start := time.Now()

		l.Start(&proc{})
		defer l.Stop()

		if enable != nil {
			enable(l)
		}

		select {
		case <-limited:
			elapsed = time.Since(start)
		case <-time.After(timeout):
			require.Fail(t, "the limiter didn't report the exceeded limit", "within %s", timeout)
		}
	})

	t.Logf("limited after %s", elapsed)

	return elapsed
}

func TestCPULimit(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		CPU: 42,
	}, 2*time.Second, nil)

	require.LessOrEqual(t, elapsed, 2*time.Second)
}

func TestCPULimitWaitFor(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		CPU:     42,
		WaitFor: 3 * time.Second,
	}, 10*time.Second, nil)

	// The limit must be exceeded for at least the time to wait for, and it's checked every second
	require.GreaterOrEqual(t, elapsed, 3*time.Second)
	require.LessOrEqual(t, elapsed, 5*time.Second)
}

func TestMemoryLimit(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		Memory: 42,
	}, 2*time.Second, nil)

	require.LessOrEqual(t, elapsed, 2*time.Second)
}

func TestMemoryLimitWaitFor(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		Memory:  42,
		WaitFor: 3 * time.Second,
	}, 10*time.Second, nil)

	require.GreaterOrEqual(t, elapsed, 3*time.Second)
	require.LessOrEqual(t, elapsed, 5*time.Second)
}

func TestGPUMemoryLimit(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		GPUMemory: 42,
	}, 2*time.Second, nil)

	require.LessOrEqual(t, elapsed, 2*time.Second)
}

func TestGPUMemoryLimitWaitFor(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		GPUMemory: 42,
		WaitFor:   3 * time.Second,
	}, 10*time.Second, nil)

	require.GreaterOrEqual(t, elapsed, 3*time.Second)
	require.LessOrEqual(t, elapsed, 5*time.Second)
}

func TestMemoryLimitSoftMode(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		Memory: 42,
		Mode:   LimitModeSoft,
	}, 2*time.Second, func(l Limiter) {
		l.Limit(false, true, false)
	})

	require.LessOrEqual(t, elapsed, 2*time.Second)
}

func TestGPUMemoryLimitSoftMode(t *testing.T) {
	t.Parallel()

	elapsed := limitTime(t, LimiterConfig{
		GPUMemory: 42,
		Mode:      LimitModeSoft,
	}, 2*time.Second, func(l Limiter) {
		l.Limit(false, false, true)
	})

	require.LessOrEqual(t, elapsed, 2*time.Second)
}
