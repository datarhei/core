package process

import (
	"bufio"
	"bytes"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	mockresources "github.com/datarhei/core/v16/internal/mock/resources"
	"github.com/datarhei/core/v16/internal/testhelper"
	"github.com/datarhei/core/v16/math/rand"
	"github.com/datarhei/core/v16/resources"
	"github.com/stretchr/testify/require"
)

// newResources returns resources with fixed values. The tests don't depend on the actual
// resource usage, and real resources take about two seconds until they report values.
func newResources() resources.Resources {
	return mockresources.New()
}

var helperBinaries sync.Map // name -> func() (string, error)

// buildBinary builds the helper program with the given name only once, such that
// tests that run in parallel don't build it at the same time.
func buildBinary(name string) (string, error) {
	build, _ := helperBinaries.LoadOrStore(name, sync.OnceValues(func() (string, error) {
		return testhelper.BuildBinary(name)
	}))

	return build.(func() (string, error))()
}

// periodicScheduler schedules a start at every multiple of interval, like a cron
// pattern, but with an interval of seconds instead of minutes.
type periodicScheduler struct {
	interval time.Duration
}

func (s *periodicScheduler) Next() (time.Duration, error) {
	return s.NextAfter(time.Now())
}

func (s *periodicScheduler) NextAfter(after time.Time) (time.Duration, error) {
	return after.Truncate(s.interval).Add(s.interval).Sub(after), nil
}

func TestProcess(t *testing.T) {
	t.Parallel()

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"10",
		},
		Reconnect:    false,
		StaleTimeout: 0,
		Resources:    newResources(),
	})

	require.Equal(t, "finished", p.Status().State)

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	require.Equal(t, "running", p.Status().State)

	time.Sleep(2 * time.Second)

	p.Stop(false, "")

	require.Eventually(t, func() bool {
		return p.Status().State == "killed"
	}, 10*time.Second, 500*time.Millisecond)

	require.Equal(t, "killed", p.Status().State)
}

func TestReconnectProcess(t *testing.T) {
	t.Parallel()

	wg := sync.WaitGroup{}
	wg.Add(1)

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"2",
		},
		Reconnect:      true,
		ReconnectDelay: 3 * time.Second,
		StaleTimeout:   0,
		OnExit: func(string) {
			wg.Done()
		},
		Resources: newResources(),
	})

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	require.Eventually(t, func() bool {
		return p.Status().State == "finished"
	}, 10*time.Second, 500*time.Millisecond)

	wg.Wait()

	require.Greater(t, p.Status().Reconnect, time.Duration(0))

	wg.Add(1)

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	require.Eventually(t, func() bool {
		return p.Status().State == "finished"
	}, 10*time.Second, 500*time.Millisecond)

	wg.Wait()

	require.Greater(t, p.Status().Reconnect, time.Duration(0))

	p.Stop(false, "")

	require.Equal(t, "finished", p.Status().State)
}

func TestStaleProcess(t *testing.T) {
	t.Parallel()

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"10",
		},
		Reconnect:    false,
		StaleTimeout: 2 * time.Second,
		Resources:    newResources(),
	})

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "killed"
	}, 10*time.Second, 500*time.Millisecond)

	p.Stop(false, "")

	require.Equal(t, "killed", p.Status().State)
}

func TestStaleReconnectProcess(t *testing.T) {
	t.Parallel()

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"10",
		},
		Reconnect:      true,
		ReconnectDelay: 2 * time.Second,
		StaleTimeout:   3 * time.Second,
		Resources:      newResources(),
	})

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "killed"
	}, 10*time.Second, 500*time.Millisecond)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	require.Eventually(t, func() bool {
		return p.Status().State == "killed"
	}, 10*time.Second, 500*time.Millisecond)

	p.Stop(false, "")

	require.Equal(t, "killed", p.Status().State)
}

func TestNonExistingProcess(t *testing.T) {
	t.Parallel()

	p, _ := New(Config{
		Binary: "sloop",
		Args: []string{
			"10",
		},
		Reconnect:      false,
		ReconnectDelay: 5 * time.Second,
		StaleTimeout:   0,
		Resources:      newResources(),
	})

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "failed"
	}, 10*time.Second, 500*time.Millisecond)

	require.Negative(t, p.Status().Reconnect)

	p.Stop(false, "")

	require.Equal(t, "failed", p.Status().State)
}

func TestNonExistingReconnectProcess(t *testing.T) {
	t.Parallel()

	p, _ := New(Config{
		Binary: "sloop",
		Args: []string{
			"10",
		},
		Reconnect:      true,
		ReconnectDelay: 2 * time.Second,
		StaleTimeout:   0,
		Resources:      newResources(),
	})

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "failed"
	}, 10*time.Second, 500*time.Millisecond)

	require.Greater(t, p.Status().Reconnect, time.Duration(0))

	p.Stop(false, "")

	require.Equal(t, "failed", p.Status().State)
}

func TestProcessFailed(t *testing.T) {
	t.Parallel()

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"hello",
		},
		Reconnect:    false,
		StaleTimeout: 0,
		Resources:    newResources(),
	})

	p.Start()

	require.Eventually(t, func() bool {
		return p.Status().State == "failed"
	}, 10*time.Second, 500*time.Millisecond)

	p.Stop(false, "")

	require.Equal(t, "failed", p.Status().State)
}

func TestFFmpegWaitStop(t *testing.T) {
	t.Parallel()

	binary, err := buildBinary("sigintwait")
	require.NoError(t, err, "Failed to build helper program")

	p, _ := New(Config{
		Binary:       binary,
		Args:         []string{},
		Reconnect:    false,
		StaleTimeout: 0,
		OnExit: func(state string) {
			time.Sleep(3 * time.Second)
		},
		Resources: newResources(),
	})

	err = p.Start()
	require.NoError(t, err)

	time.Sleep(time.Second)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	start := time.Now()
	err = p.Stop(true, "")
	require.NoError(t, err)

	require.Greater(t, time.Since(start), 2*time.Second)

	require.Equal(t, "finished", p.Status().State)
}

func TestFFmpegKill(t *testing.T) {
	t.Parallel()

	binary, err := buildBinary("sigint")
	require.NoError(t, err, "Failed to build helper program")

	p, _ := New(Config{
		Binary:       binary,
		Args:         []string{},
		Reconnect:    false,
		StaleTimeout: 0,
		Resources:    newResources(),
	})

	err = p.Start()
	require.NoError(t, err)

	time.Sleep(time.Second)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	p.Stop(false, "")

	require.Eventually(t, func() bool {
		return p.Status().State == "finished"
	}, 10*time.Second, 500*time.Millisecond)
}

func TestProcessForceKill(t *testing.T) {
	t.Parallel()

	binary, err := buildBinary("ignoresigint")
	require.NoError(t, err, "Failed to build helper program")

	p, _ := New(Config{
		Binary:       binary,
		Args:         []string{},
		Reconnect:    false,
		StaleTimeout: 0,
		Resources:    newResources(),
	})

	err = p.Start()
	require.NoError(t, err)

	time.Sleep(time.Second)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	start := time.Now()

	p.Stop(false, "")

	require.Eventually(t, func() bool {
		return p.Status().State == "finishing"
	}, 10*time.Second, 500*time.Millisecond)

	require.Eventually(t, func() bool {
		return p.Status().State == "killed"
	}, 10*time.Second, 500*time.Millisecond)

	require.Greater(t, time.Since(start), 5*time.Second)
}

func TestProcessDuration(t *testing.T) {
	t.Parallel()

	binary, err := buildBinary("sigint")
	require.NoError(t, err, "Failed to build helper program")

	p, err := New(Config{
		Binary:    binary,
		Args:      []string{},
		Timeout:   3 * time.Second,
		Resources: newResources(),
	})
	require.NoError(t, err)

	status := p.Status()
	require.Equal(t, "stop", status.Order)
	require.Equal(t, "finished", status.State)

	start := time.Now()

	err = p.Start()
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	status = p.Status()
	require.Equal(t, "start", status.Order)

	require.Eventually(t, func() bool {
		return p.Status().State == "finished"
	}, 10*time.Second, 500*time.Millisecond)

	require.InEpsilon(t, float64(3), time.Since(start).Seconds(), 1)

	status = p.Status()
	require.Equal(t, "start", status.Order)
	require.Equal(t, "finished", status.State)

	px := p.(*process)

	px.stopTimerLock.Lock()
	stopTimer := px.stopTimer
	px.stopTimerLock.Unlock()

	require.Nil(t, stopTimer)
}

func TestProcessSchedulePointInTime(t *testing.T) {
	t.Parallel()

	now := time.Now()
	s, err := NewScheduler(now.Add(5 * time.Second).Format(time.RFC3339))
	require.NoError(t, err)

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"5",
		},
		Reconnect: false,
		Scheduler: s,
		Resources: newResources(),
	})

	status := p.Status()
	require.Equal(t, "stop", status.Order)
	require.Equal(t, "finished", status.State)

	err = p.Start()
	require.NoError(t, err)

	status = p.Status()
	require.Equal(t, "start", status.Order)
	require.Equal(t, "finished", status.State)
	require.Positive(t, status.Reconnect)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	require.InEpsilon(t, time.Since(now).Seconds(), 5, 1)

	require.Eventually(t, func() bool {
		return p.Status().State == "finished"
	}, 10*time.Second, 500*time.Millisecond)

	status = p.Status()
	require.Equal(t, "finished", status.State)
	require.Negative(t, status.Reconnect)
}

func TestProcessSchedulePointInTimeGone(t *testing.T) {
	t.Parallel()

	now := time.Now()
	s, err := NewScheduler(now.Add(-5 * time.Second).Format(time.RFC3339))
	require.NoError(t, err)

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"5",
		},
		Reconnect: false,
		Scheduler: s,
		Resources: newResources(),
	})

	status := p.Status()
	require.Equal(t, "stop", status.Order)
	require.Equal(t, "finished", status.State)

	err = p.Start()
	require.NoError(t, err)

	status = p.Status()
	require.Equal(t, "start", status.Order)
	require.Equal(t, "finished", status.State)
	require.Negative(t, status.Reconnect)

	// Nothing will be started
	time.Sleep(2 * time.Second)

	status = p.Status()
	require.Equal(t, "start", status.Order)
	require.Equal(t, "finished", status.State)

	err = p.Stop(false, "")
	require.NoError(t, err)

	status = p.Status()
	require.Equal(t, "stop", status.Order)
}

func TestProcessScheduleCronNoNext(t *testing.T) {
	t.Parallel()

	// There's no 30th of February
	s, err := NewScheduler("0 0 30 2 *")
	require.NoError(t, err)

	_, err = s.Next()
	require.Error(t, err)

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"5",
		},
		Reconnect: false,
		Scheduler: s,
		Resources: newResources(),
	})

	err = p.Start()
	require.NoError(t, err)

	status := p.Status()
	require.Equal(t, "start", status.Order)
	require.Equal(t, "finished", status.State)
	require.Negative(t, status.Reconnect)
}

func TestProcessScheduleCron(t *testing.T) {
	t.Parallel()

	// A periodic schedule like "* * * * *", but every 3 seconds instead of every minute. Parsing
	// cron patterns is tested with the scheduler.
	s := &periodicScheduler{interval: 3 * time.Second}

	p, _ := New(Config{
		Binary: "sleep",
		Args: []string{
			"1",
		},
		Reconnect: false,
		Scheduler: s,
		Resources: newResources(),
	})

	status := p.Status()
	require.Equal(t, "stop", status.Order)
	require.Equal(t, "finished", status.State)

	err := p.Start()
	require.NoError(t, err)

	status = p.Status()
	require.Positive(t, status.Reconnect)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 100*time.Millisecond)

	require.Eventually(t, func() bool {
		return p.Status().State == "finished"
	}, 10*time.Second, 500*time.Millisecond)

	status = p.Status()
	require.Equal(t, "finished", status.State)
	require.Positive(t, status.Reconnect)
}

func TestProcessDelayNoScheduler(t *testing.T) {
	t.Parallel()

	p, _ := New(Config{
		Binary:         "sleep",
		Reconnect:      false,
		ReconnectDelay: 5 * time.Second,
		Resources:      newResources(),
	})

	px := p.(*process)

	// negative delay for finished process
	d := px.delay(stateFinished)
	require.Less(t, d, time.Duration(0))

	// negative delay for failed process
	d = px.delay(stateFailed)
	require.Less(t, d, time.Duration(0))

	p, _ = New(Config{
		Binary:         "sleep",
		Reconnect:      true,
		ReconnectDelay: 5 * time.Second,
		Resources:      newResources(),
	})

	px = p.(*process)

	// positive delay for finished process
	d = px.delay(stateFinished)
	require.Greater(t, d, time.Duration(0))

	// positive delay for failed process
	d = px.delay(stateFailed)
	require.Greater(t, d, time.Duration(0))
}

func TestProcessDelaySchedulerNoReconnect(t *testing.T) {
	t.Parallel()

	now := time.Now()
	s, err := NewScheduler(now.Add(5 * time.Second).Format(time.RFC3339))
	require.NoError(t, err)

	p, _ := New(Config{
		Binary:         "sleep",
		Reconnect:      false,
		ReconnectDelay: 1 * time.Second,
		Scheduler:      s,
		Resources:      newResources(),
	})

	px := p.(*process)

	// scheduled delay for finished process
	d := px.delay(stateFinished)
	require.Greater(t, d, time.Second)

	// scheduled delay for failed process
	d = px.delay(stateFailed)
	require.Greater(t, d, time.Second)

	now = time.Now()
	s, err = NewScheduler(now.Add(-5 * time.Second).Format(time.RFC3339))
	require.NoError(t, err)

	p, _ = New(Config{
		Binary:         "sleep",
		Reconnect:      false,
		ReconnectDelay: 1 * time.Second,
		Scheduler:      s,
		Resources:      newResources(),
	})

	px = p.(*process)

	// negative delay for finished process
	d = px.delay(stateFinished)
	require.Less(t, d, time.Duration(0))

	// negative delay for failed process
	d = px.delay(stateFailed)
	require.Less(t, d, time.Duration(0))
}

func TestProcessDelaySchedulerReconnect(t *testing.T) {
	t.Parallel()

	now := time.Now()
	s, err := NewScheduler(now.Add(5 * time.Second).Format(time.RFC3339))
	require.NoError(t, err)

	p, _ := New(Config{
		Binary:         "sleep",
		Reconnect:      true,
		ReconnectDelay: 1 * time.Second,
		Scheduler:      s,
		Resources:      newResources(),
	})

	px := p.(*process)

	// scheduled delay for finished process
	d := px.delay(stateFinished)
	require.Greater(t, d, time.Second)

	// reconnect delay for failed process
	d = px.delay(stateFailed)
	require.Equal(t, d, time.Second)

	now = time.Now()
	s, err = NewScheduler(now.Add(-5 * time.Second).Format(time.RFC3339))
	require.NoError(t, err)

	p, _ = New(Config{
		Binary:         "sleep",
		Reconnect:      true,
		ReconnectDelay: 1 * time.Second,
		Scheduler:      s,
		Resources:      newResources(),
	})

	px = p.(*process)

	// negative delay for finished process
	d = px.delay(stateFinished)
	require.Less(t, d, time.Duration(0))

	// reconnect delay for failed process
	d = px.delay(stateFailed)
	require.Equal(t, d, time.Second)

	now = time.Now()
	s, err = NewScheduler(now.Add(5 * time.Second).Format(time.RFC3339))
	require.NoError(t, err)

	p, _ = New(Config{
		Binary:         "sleep",
		Reconnect:      true,
		ReconnectDelay: 10 * time.Second,
		Scheduler:      s,
		Resources:      newResources(),
	})

	px = p.(*process)

	// scheduled delay for failed process
	d = px.delay(stateFailed)
	require.Less(t, d, 10*time.Second)
}

func TestProcessCallbacks(t *testing.T) {
	t.Parallel()

	var args []string
	onBeforeStart := false
	onStart := false
	onExit := ""
	onState := []string{}

	lock := sync.Mutex{}
	wg := sync.WaitGroup{}

	wg.Add(1)

	p, err := New(Config{
		Binary: "sleep",
		Args: []string{
			"2",
		},
		Reconnect: false,
		OnBeforeStart: func(a []string) ([]string, error) {
			lock.Lock()
			defer lock.Unlock()

			onBeforeStart = true

			args = make([]string, len(a))
			copy(args, a)
			return a, nil
		},
		OnStart: func() {
			lock.Lock()
			defer lock.Unlock()

			onStart = true
		},
		OnExit: func(state string) {
			lock.Lock()
			defer lock.Unlock()

			onExit = state

			wg.Done()
		},
		OnStateChange: func(from, to string) {
			lock.Lock()
			defer lock.Unlock()

			onState = append(onState, from+"/"+to)
		},
		Resources: newResources(),
	})
	require.NoError(t, err)

	err = p.Start()
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 500*time.Millisecond)

	require.Eventually(t, func() bool {
		return p.Status().State == "finished"
	}, 10*time.Second, 500*time.Millisecond)

	wg.Wait()

	lock.Lock()
	require.ElementsMatch(t, []string{"2"}, args)
	require.True(t, onBeforeStart)
	require.True(t, onStart)
	require.Equal(t, stateFinished.String(), onExit)
	require.ElementsMatch(t, []string{
		"finished/starting",
		"starting/running",
		"running/finished",
	}, onState)
	lock.Unlock()
}

func TestProcessCallbacksOnBeforeStart(t *testing.T) {
	t.Parallel()

	parser := NewBufferParser()
	p, err := New(Config{
		Binary: "sleep",
		Args: []string{
			"2",
		},
		Parser:         parser,
		Reconnect:      true,
		ReconnectDelay: 10 * time.Second,
		OnBeforeStart: func(a []string) ([]string, error) {
			return a, fmt.Errorf("no, not now")
		},
		Resources: newResources(),
	})
	require.NoError(t, err)

	err = p.Start()
	require.Error(t, err)

	require.Eventually(t, func() bool {
		return p.Status().State == "failed"
	}, 10*time.Second, 500*time.Millisecond)

	status := p.Status()

	require.Equal(t, "failed", status.State)
	require.Equal(t, "start", status.Order)
	require.Positive(t, status.Reconnect)

	lines := parser.Log()
	require.Equal(t, 1, len(lines))
	require.Equal(t, "no, not now", lines[0].Data)
}

func BenchmarkScannerText(b *testing.B) {
	data := []byte{}

	for i := 0; i < 1000; i++ {
		line := rand.String(100) + "\n"
		data = append(data, []byte(line)...)
	}

	lastline := ""

	for b.Loop() {
		r := bytes.NewReader(data)
		scanner := bufio.NewScanner(r)
		scanner.Split(bufio.ScanLines)

		for scanner.Scan() {
			line := scanner.Text()

			lastline = line
		}

		err := scanner.Err()
		require.NoError(b, err)
	}

	fmt.Printf("%s\n", lastline)
}

func BenchmarkScannerBytes(b *testing.B) {
	data := []byte{}

	for i := 0; i < 1000; i++ {
		line := rand.String(100) + "\n"
		data = append(data, []byte(line)...)
	}

	lastline := []byte{}

	for b.Loop() {
		r := bytes.NewReader(data)
		scanner := bufio.NewScanner(r)
		scanner.Split(bufio.ScanLines)

		for scanner.Scan() {
			line := scanner.Bytes()

			lastline = line
		}

		err := scanner.Err()
		require.NoError(b, err)
	}

	fmt.Printf("%s\n", lastline)
}

// lockedParser is a parser that records the lines and can be read while the process runs.
type lockedParser struct {
	lock  sync.Mutex
	lines []string
}

func (p *lockedParser) Parse(line []byte) uint64 {
	p.lock.Lock()
	defer p.lock.Unlock()

	p.lines = append(p.lines, string(line))

	return 1
}

func (p *lockedParser) Stop(string, Usage) {}
func (p *lockedParser) ResetStats()        {}
func (p *lockedParser) ResetLog()          {}
func (p *lockedParser) Log() []Line        { return nil }
func (p *lockedParser) IsRunning() bool    { return true }

func (p *lockedParser) Lines() []string {
	p.lock.Lock()
	defer p.lock.Unlock()

	return append([]string{}, p.lines...)
}

func TestProcessStopWhileStartFails(t *testing.T) {
	t.Parallel()

	failing := atomic.Bool{}
	parser := &lockedParser{}

	p, err := New(Config{
		Binary:         "sleep",
		Args:           []string{"10"},
		Parser:         parser,
		Reconnect:      true,
		ReconnectDelay: 100 * time.Millisecond,
		OnBeforeStart: func(a []string) ([]string, error) {
			if failing.Load() {
				// The start takes a while and fails, e.g. because resolving the
				// arguments is slow
				time.Sleep(time.Second)
				return nil, fmt.Errorf("start failed")
			}

			return a, nil
		},
		Resources: newResources(),
	})
	require.NoError(t, err)

	require.NoError(t, p.Start())

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 50*time.Millisecond)

	// The process exits, the restart fails after a while
	failing.Store(true)
	require.NoError(t, syscall.Kill(int(p.Status().PID), syscall.SIGKILL))

	require.Eventually(t, func() bool {
		return p.Status().State == "starting"
	}, 10*time.Second, 10*time.Millisecond)

	// Stopping while the start fails is not an error, and doesn't signal the
	// process of the previous run
	require.NoError(t, p.Stop(true, "stopped while starting"))

	status := p.Status()
	require.Equal(t, "failed", status.State)
	require.Equal(t, "stop", status.Order)

	for _, line := range parser.Lines() {
		require.NotContains(t, line, "process already finished")
	}

	// The next run doesn't end with the reason of that stop
	failing.Store(false)
	require.NoError(t, p.Start())

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 50*time.Millisecond)

	require.NoError(t, p.Stop(true, "stopped while running"))

	details := []string{}
	for _, line := range parser.Lines() {
		if strings.HasPrefix(line, "Details: ") {
			details = append(details, line)
		}
	}

	require.Equal(t, []string{"Details: stopped while running"}, details)
}

func TestProcessStatusWhileStarting(t *testing.T) {
	t.Parallel()

	n := atomic.Int64{}

	p, err := New(Config{
		Binary:         "sleep",
		Args:           []string{"0"},
		Reconnect:      true,
		ReconnectDelay: 10 * time.Millisecond,
		OnBeforeStart: func(a []string) ([]string, error) {
			// Different arguments for each start, all of the same form
			return []string{fmt.Sprintf("0.0%d", n.Add(1)%10)}, nil
		},
		Resources: newResources(),
	})
	require.NoError(t, err)

	done := make(chan struct{})
	checked := make(chan struct{})

	// Read the status while the process starts again and again
	go func() {
		defer close(checked)

		for {
			select {
			case <-done:
				return
			default:
			}

			args := p.Status().CommandArgs
			if len(args) != 1 || !strings.HasPrefix(args[0], "0") {
				t.Errorf("incomplete command line: %q", args)
				return
			}
		}
	}()

	require.NoError(t, p.Start())

	require.Eventually(t, func() bool {
		return n.Load() > 20
	}, 10*time.Second, 10*time.Millisecond)

	close(done)
	<-checked

	require.NoError(t, p.Stop(true, ""))
}

func TestProcessNoRestartAfterStopWhileStartFails(t *testing.T) {
	t.Parallel()

	failing := atomic.Bool{}

	p, err := New(Config{
		Binary:         "sleep",
		Args:           []string{"10"},
		Reconnect:      true,
		ReconnectDelay: 100 * time.Millisecond,
		OnBeforeStart: func(a []string) ([]string, error) {
			// The first restart takes a while and fails, the later ones succeed
			if failing.CompareAndSwap(true, false) {
				time.Sleep(time.Second)
				return nil, fmt.Errorf("start failed")
			}

			return a, nil
		},
		Resources: newResources(),
	})
	require.NoError(t, err)

	require.NoError(t, p.Start())

	require.Eventually(t, func() bool {
		return p.Status().State == "running"
	}, 10*time.Second, 50*time.Millisecond)

	// The process exits, its restart fails after a while, and it's stopped meanwhile
	failing.Store(true)
	require.NoError(t, syscall.Kill(int(p.Status().PID), syscall.SIGKILL))

	require.Eventually(t, func() bool {
		return p.Status().State == "starting"
	}, 10*time.Second, 10*time.Millisecond)

	require.NoError(t, p.Stop(true, "stopped while starting"))

	// The stopped process doesn't start again
	starting := p.Status().States.Starting

	time.Sleep(2 * time.Second)

	status := p.Status()
	require.Equal(t, "stop", status.Order)
	require.Equal(t, "failed", status.State)
	require.Equal(t, starting, status.States.Starting)
	require.Equal(t, time.Duration(-1), status.Reconnect)
}
