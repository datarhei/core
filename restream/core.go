package restream

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/ffmpeg"
	"github.com/datarhei/core/v16/ffmpeg/skills"
	"github.com/datarhei/core/v16/glob"
	"github.com/datarhei/core/v16/io/fs"
	"github.com/datarhei/core/v16/log"
	"github.com/datarhei/core/v16/net"
	"github.com/datarhei/core/v16/net/url"
	"github.com/datarhei/core/v16/resources"
	"github.com/datarhei/core/v16/restream/app"
	rfs "github.com/datarhei/core/v16/restream/fs"
	"github.com/datarhei/core/v16/restream/replace"
	"github.com/datarhei/core/v16/restream/rewrite"
	"github.com/datarhei/core/v16/restream/store"
	"github.com/datarhei/core/v16/zone"

	"github.com/Masterminds/semver/v3"
)

// The Restreamer interface
type Restreamer interface {
	ID() string           // ID of this instance
	Name() string         // Arbitrary name of this instance
	CreatedAt() time.Time // Time of when this instance has been created
	Start()               // Start all processes that have a "start" order
	Stop()                // Stop all running process but keep their "start" order

	Skills() skills.Skills                          // Get the ffmpeg skills
	ReloadSkills() error                            // Reload the ffmpeg skills
	SetMetadata(key string, data interface{}) error // Set general metadata
	GetMetadata(key string) (interface{}, error)    // Get previously set general metadata

	AddProcess(config *app.Config) error                                                                              // Add a new process
	GetProcessIDs(idpattern, refpattern, ownerpattern, domainpattern, zonepattern string) []app.ProcessID             // Get a list of process IDs based on patterns for ID, reference, owner, domain, and zone
	DeleteProcess(id app.ProcessID, purge bool) error                                                                 // Delete a process
	UpdateProcess(id app.ProcessID, config *app.Config, force bool) error                                             // Update a process
	StartProcess(id app.ProcessID) error                                                                              // Start a process
	StopProcess(id app.ProcessID) error                                                                               // Stop a process
	StopProcessWithReason(id app.ProcessID, reason string) error                                                      // Stop a process
	RestartProcess(id app.ProcessID) error                                                                            // Restart a process
	RestartProcessWithReason(id app.ProcessID, reason string) error                                                   // Restart a process
	ReloadProcess(id app.ProcessID) error                                                                             // Reload a process
	ReloadProcessWithReason(id app.ProcessID, reason string) error                                                    // Reload a process
	GetProcess(id app.ProcessID) (*app.Process, error)                                                                // Get a process
	GetProcessState(id app.ProcessID) (*app.State, error)                                                             // Get the state of a process
	GetProcessReport(id app.ProcessID) (*app.Report, error)                                                           // Get the logs of a process
	SetProcessReport(id app.ProcessID, report *app.Report) error                                                      // Set the log history of a process
	SearchProcessLogHistory(idpattern, refpattern, state string, from, to *time.Time) []app.ReportHistorySearchResult // Search the log history of all processes
	GetPlayout(id app.ProcessID, inputid string) (string, error)                                                      // Get the URL of the playout API for a process
	SetProcessMetadata(id app.ProcessID, key string, data interface{}) error                                          // Set metatdata to a process
	GetProcessMetadata(id app.ProcessID, key string) (interface{}, error)                                             // Get previously set metadata from a process

	Probe(config *app.Config, timeout time.Duration) app.Probe // Probe a process with specific timeout
	Validate(config *app.Config) error                         // Validate a process config

	Events() (<-chan event.Event, event.CancelFunc, error)
}

// Config is the required configuration for a new restreamer instance.
type Config struct {
	ID           string
	Name         string
	Store        store.Store
	Filesystems  []fs.Filesystem
	Replace      replace.Replacer
	Rewrite      rewrite.Rewriter
	FFmpeg       ffmpeg.FFmpeg
	MaxProcesses int64
	Resources    resources.Resources
	Zones        zone.Manager // Optional, checks the zone limits of the processes
	Logger       log.Logger

	// CleanupInterval is the interval for applying the cleanup rules of the process
	// outputs to the filesystems. Defaults to 5 seconds.
	CleanupInterval time.Duration
}

type restream struct {
	id        string
	name      string
	createdAt time.Time
	store     store.Store
	ffmpeg    ffmpeg.FFmpeg
	maxProc   int64
	nProc     int64
	fs        struct {
		list []rfs.Filesystem
	}
	replace  replace.Replacer
	rewrite  rewrite.Rewriter
	tasks    *Storage               // domain:ProcessID
	metadata map[string]interface{} // global metadata
	logger   log.Logger

	resources       resources.Resources
	enableSoftLimit bool

	zones zone.Manager

	lock sync.RWMutex

	cancelObserver context.CancelFunc

	startOnce sync.Once
	stopOnce  sync.Once

	events *event.PubSub
}

// New returns a new instance that implements the Restreamer interface
func New(config Config) (Restreamer, error) {
	r := &restream{
		id:        config.ID,
		name:      config.Name,
		createdAt: time.Now(),
		store:     config.Store,
		replace:   config.Replace,
		rewrite:   config.Rewrite,
		logger:    config.Logger,
		tasks:     NewStorage(),
		metadata:  map[string]interface{}{},
		events:    event.NewPubSub(),
		zones:     config.Zones,
	}

	if r.logger == nil {
		r.logger = log.New("")
	}

	if len(config.Filesystems) == 0 {
		return nil, fmt.Errorf("at least one filesystem must be provided")
	}

	cleanupInterval := config.CleanupInterval
	if cleanupInterval <= 0 {
		cleanupInterval = 5 * time.Second
	}

	for _, fs := range config.Filesystems {
		newfs, err := rfs.New(rfs.Config{
			FS:       fs,
			Interval: cleanupInterval,
			Logger:   r.logger.WithComponent("Cleanup"),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to create cleaup fs for %s", fs.Name())
		}

		r.fs.list = append(r.fs.list, newfs)
	}

	if r.replace == nil {
		r.replace = replace.New()
	}

	r.ffmpeg = config.FFmpeg
	if r.ffmpeg == nil {
		return nil, fmt.Errorf("ffmpeg must be provided")
	}

	r.maxProc = config.MaxProcesses
	r.resources = config.Resources
	if r.resources == nil {
		rsc, err := resources.New(resources.Config{})
		if err != nil {
			return nil, fmt.Errorf("failed to create dummy resource manager: %w", err)
		}

		r.resources = rsc
	}

	r.enableSoftLimit = r.resources.HasLimits()

	if err := r.load(); err != nil {
		return nil, fmt.Errorf("failed to load data from DB: %w", err)
	}

	r.save()

	r.stopOnce.Do(func() {})

	return r, nil
}

func (r *restream) Start() {
	r.startOnce.Do(func() {
		r.lock.Lock()
		defer r.lock.Unlock()

		ctx, cancel := context.WithCancel(context.Background())
		r.cancelObserver = cancel

		if r.enableSoftLimit {
			go r.resourceObserver(ctx, r.resources, time.Second)
		}

		go r.emptyDirsObserver(ctx, emptyDirsInterval, emptyDirsMinAge)

		r.tasks.Range(func(id app.ProcessID, t *task) bool {
			t.Restore()

			// The filesystem cleanup rules can be set
			patterns, _ := r.compileCleanup(t.ResolvedConfig())
			r.setCleanup(id, patterns)

			return true
		})

		for _, fs := range r.fs.list {
			fs.Start()
		}

		r.stopOnce = sync.Once{}
	})
}

func (r *restream) Stop() {
	r.stopOnce.Do(func() {
		r.lock.Lock()
		defer r.lock.Unlock()

		wg := sync.WaitGroup{}

		// Stop the currently running processes without altering their order such that on a subsequent
		// Start() they will get restarted.

		r.tasks.Range(func(_ app.ProcessID, t *task) bool {
			wg.Add(1)
			go func(t *task) {
				defer wg.Done()
				t.Kill("Shutting down restreamer")
				t.parser.Destroy()
			}(t)

			return true
		})

		wg.Wait()

		r.tasks.Range(func(id app.ProcessID, t *task) bool {
			r.unsetCleanup(id, false)
			return true
		})

		r.cancelObserver()

		// Stop the cleanup jobs
		for _, fs := range r.fs.list {
			fs.Stop()
		}

		r.startOnce = sync.Once{}
	})
}

const (
	// emptyDirsInterval is the interval for removing empty directories.
	emptyDirsInterval = 10 * time.Minute

	// emptyDirsMinAge is the time a directory has to be unchanged before it's removed.
	emptyDirsMinAge = 10 * time.Minute
)

func (r *restream) emptyDirsObserver(ctx context.Context, interval, minAge time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.removeEmptyDirs(minAge)
		}
	}
}

// removeEmptyDirs removes the empty directories that haven't been changed for minAge
// from the filesystems with real directories. Jobs that write into their own directory
// leave it behind after their files have been removed. The directories of the outputs
// of all processes are kept, because ffmpeg doesn't create them. They are only created
// when a process starts. Returns the number of removed directories.
func (r *restream) removeEmptyDirs(minAge time.Duration) int {
	removed := 0

	for _, fs := range r.fs.list {
		basedir := "/"
		if fs.Type() == "disk" {
			basedir = fs.Metadata("base")
		}

		keep := r.outputDirs(basedir)

		n := fs.RemoveEmptyDirs(minAge, func(dir string) bool {
			_, ok := keep[dir]
			return ok
		})

		if n != 0 {
			r.logger.Info().WithFields(log.Fields{
				"filesystem": fs.Name(),
				"dirs":       n,
			}).Log("Removed empty directories")
		}

		removed += n
	}

	return removed
}

// outputDirs returns the directories of the output files of all processes, relative
// to basedir, e.g. "/a/b". The config of the last start of a process is used, because
// its dynamic placeholders are resolved.
func (r *restream) outputDirs(basedir string) map[string]struct{} {
	dirs := map[string]struct{}{}

	r.tasks.Range(func(_ app.ProcessID, t *task) bool {
		config := t.StartConfig()
		if config == nil {
			config = t.ResolvedConfig()
		}

		for _, output := range config.Output {
			address, isFile, err := validateOutputAddress(output.Address, basedir, r.ffmpeg)
			if err != nil || !isFile {
				continue
			}

			for _, file := range outputFiles(address) {
				dir := filepath.Dir(strings.TrimPrefix(file, basedir))
				dirs[filepath.Join("/", dir)] = struct{}{}
			}
		}

		return true
	})

	return dirs
}

func (r *restream) resourceObserver(ctx context.Context, rsc resources.Resources, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	limitCPU, limitMemory := false, false
	var limitGPUs []bool = nil

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cpu, memory, gpu := rsc.ShouldLimit()

			hasChanges := false

			if cpu != limitCPU {
				limitCPU = cpu
				hasChanges = true
			}

			if memory != limitMemory {
				limitMemory = memory
				hasChanges = true
			}

			if limitGPUs == nil {
				limitGPUs = make([]bool, len(gpu))
			}

			for i, g := range gpu {
				if g != limitGPUs[i] {
					limitGPUs[i] = g
					hasChanges = true
				}
			}

			if !hasChanges {
				break
			}

			r.tasks.Range(func(id app.ProcessID, t *task) bool {
				limitGPU := false
				gpuindex := t.GetHWDevice()
				if gpuindex >= 0 && len(limitGPUs) >= gpuindex+1 {
					limitGPU = limitGPUs[gpuindex]
				}
				if t.Limit(limitCPU, limitMemory, limitGPU) {
					t.logger.Debug().WithFields(log.Fields{
						"limit_cpu":    limitCPU,
						"limit_memory": limitMemory,
						"limit_gpu":    limitGPU,
					}).Log("Limiting process CPU, memory, and GPU consumption")
				}

				return true
			})
		}
	}
}

func (r *restream) load() error {
	if r.store == nil {
		return nil
	}

	data, err := r.store.Load()

	if err != nil {
		return err
	}

	tasks := NewStorage()

	skills := r.ffmpeg.Skills()
	ffversion := skills.FFmpeg.Version

	if v, err := semver.NewVersion(ffversion); err == nil {
		// Remove the patch level for the constraint
		ffversion = fmt.Sprintf("%d.%d.0", v.Major(), v.Minor())
	}

	for _, domain := range data.Process {
		for _, p := range domain {
			if len(p.Process.Config.FFVersion) == 0 {
				p.Process.Config.FFVersion = "^" + ffversion
			}

			t := NewTask(p.Process, r.logger.WithFields(log.Fields{
				"id":        p.Process.ID,
				"owner":     p.Process.Owner,
				"domain":    p.Process.Domain,
				"reference": p.Process.Reference,
				"zone":      zone.NormalizeID(p.Process.Config.Zone),
			}))

			t.ImportMetadata(p.Metadata)

			// Replace all placeholders in the config
			resolveStaticPlaceholders(t.config, r.replace)

			tasks.LoadAndStore(t.ID(), t)
		}
	}

	// Now that all tasks are defined and all placeholders are
	// replaced, we can resolve references and validate the
	// inputs and outputs.

	tasks.Range(func(_ app.ProcessID, t *task) bool {
		// Just warn if the ffmpeg version constraint doesn't match the available ffmpeg version
		if c, err := semver.NewConstraint(t.config.FFVersion); err == nil {
			if v, err := semver.NewVersion(skills.FFmpeg.Version); err == nil {
				if !c.Check(v) {
					t.logger.Warn().WithFields(log.Fields{
						"constraint": t.config.FFVersion,
						"version":    skills.FFmpeg.Version,
					}).WithError(fmt.Errorf("available FFmpeg version doesn't fit constraint; you have to update this process to adjust the constraint")).Log("")
				}
			} else {
				t.logger.Warn().WithError(err).Log("")
			}
		} else {
			t.logger.Warn().WithError(err).Log("")
		}

		// Validate config with all placeholders and references resolved. However, we need to take
		// care that the config with the task keeps its dynamic placeholders for process starts.
		config, err := r.resolveStartConfig(tasks, t.config, "0")
		if err != nil {
			t.logger.Warn().WithError(err).Log("Ignoring")
			return true
		}

		_, err = validateConfig(config, r.fs.list, r.ffmpeg)
		if err != nil {
			t.logger.Warn().WithError(err).Log("Ignoring")
			return true
		}

		err = r.setPlayoutPorts(t)
		if err != nil {
			t.logger.Warn().WithError(err).Log("Ignoring")
			return true
		}

		t.command = t.config.CreateCommand()
		t.parser = r.ffmpeg.NewProcessParser(t.logger, t.String(), t.reference, t.config.LogPatterns)

		limitMode := "hard"
		if r.enableSoftLimit {
			limitMode = "soft"
		}

		ffmpeg, err := r.ffmpeg.New(ffmpeg.ProcessConfig{
			Binary:          t.config.Binary,
			Reconnect:       t.config.Reconnect,
			ReconnectDelay:  time.Duration(t.config.ReconnectDelay) * time.Second,
			StaleTimeout:    time.Duration(t.config.StaleTimeout) * time.Second,
			Timeout:         time.Duration(t.config.Timeout) * time.Second,
			LimitCPU:        t.config.LimitCPU,
			LimitMemory:     t.config.LimitMemory,
			LimitGPUUsage:   t.config.LimitGPU.Usage,
			LimitGPUEncoder: t.config.LimitGPU.Encoder,
			LimitGPUDecoder: t.config.LimitGPU.Decoder,
			LimitGPUMemory:  t.config.LimitGPU.Memory,
			LimitDuration:   time.Duration(t.config.LimitWaitFor) * time.Second,
			LimitLogRate:    t.config.LimitLogRate,
			LimitMode:       limitMode,
			Scheduler:       t.config.Scheduler,
			Args:            t.command,
			Parser:          t.parser,
			Logger:          t.logger,
			OnBeforeStart:   r.onBeforeStart(t.config.Clone()),
		})
		if err != nil {
			return true
		}

		t.ffmpeg = ffmpeg

		r.events.Consume(t.parser, t.RewriteEvent)

		return true
	})

	r.tasks.Clear(func(_ app.ProcessID, t *task) bool {
		t.Destroy()
		return true
	})
	r.tasks = tasks

	// The existing processes claim their resources regardless of the zone limits.
	if r.zones != nil {
		r.tasks.Range(func(_ app.ProcessID, t *task) bool {
			r.zones.Register(zone.ClaimFromConfig(t.Config()))
			return true
		})
	}

	r.metadata = data.Metadata

	return nil
}

func (r *restream) save() {
	if r.store == nil {
		return
	}

	data := store.NewData()

	r.tasks.Range(func(tid app.ProcessID, t *task) bool {
		domain := data.Process[tid.Domain]
		if domain == nil {
			domain = map[string]store.Process{}
		}

		domain[tid.ID] = store.Process{
			Process:  t.process.Clone(),
			Metadata: t.metadata,
		}

		data.Process[tid.Domain] = domain

		return true
	})

	data.Metadata = r.metadata

	r.store.Store(data)
}

func (r *restream) ID() string {
	return r.id
}

func (r *restream) Name() string {
	return r.name
}

func (r *restream) CreatedAt() time.Time {
	return r.createdAt
}

func (r *restream) AddProcess(config *app.Config) error {
	tid := app.ProcessID{
		ID:     config.ID,
		Domain: config.Domain,
	}

	if r.tasks.Has(tid) {
		return ErrProcessExists
	}

	t, err := r.createTask(config)
	if err != nil {
		return err
	}

	claim := zone.ClaimFromConfig(config)

	if r.zones != nil {
		if err := r.zones.Acquire(nil, claim); err != nil {
			t.Destroy()
			return err
		}
	}

	_, ok := r.tasks.LoadOrStore(tid, t)
	if ok {
		t.Destroy()
		r.releaseZone(claim)
		return ErrProcessExists
	}

	// set filesystem cleanup rules
	patterns, err := r.compileCleanup(t.ResolvedConfig())
	if err != nil {
		r.tasks.LoadAndDelete(tid)
		t.Destroy()
		r.releaseZone(claim)
		return err
	}
	r.setCleanup(tid, patterns)

	err = t.Restore()
	if err != nil {
		r.tasks.LoadAndDelete(tid)
		t.Destroy()
		r.releaseZone(claim)
		return err
	}

	r.save()

	return nil
}

// releaseZone releases the resources the process claimed in its zone.
func (r *restream) releaseZone(claim *zone.Claim) {
	if r.zones == nil {
		return
	}

	r.zones.Release(claim)
}

// createTask creates a new task based on a process config.
func (r *restream) createTask(config *app.Config) (*task, error) {
	id := strings.TrimSpace(config.ID)

	if len(id) == 0 {
		return nil, fmt.Errorf("an empty ID is not allowed: %w", ErrInvalidProcessConfig)
	}

	config.FFVersion = "^" + r.ffmpeg.Skills().FFmpeg.Version
	if v, err := semver.NewVersion(config.FFVersion); err == nil {
		// Remove the patch level for the constraint
		config.FFVersion = fmt.Sprintf("^%d.%d.0", v.Major(), v.Minor())
	}

	process := &app.Process{
		ID:        config.ID,
		Owner:     config.Owner,
		Domain:    config.Domain,
		Reference: config.Reference,
		Config:    config.Clone(),
		Order:     app.NewOrder("stop"),
		CreatedAt: time.Now().Unix(),
	}

	process.UpdatedAt = process.CreatedAt

	if config.Autostart {
		process.Order.Set("start")
	}

	t := NewTask(process, r.logger.WithFields(log.Fields{
		"id":        process.ID,
		"owner":     process.Owner,
		"reference": process.Reference,
		"domain":    process.Domain,
		"zone":      zone.NormalizeID(config.Zone),
	}))

	resolveStaticPlaceholders(t.config, r.replace)

	{
		// Validate config with all placeholders and references resolved. However, we need to take
		// care that the config with the task keeps its dynamic placeholders for process starts.
		config, err := r.resolveStartConfig(r.tasks, t.config, "0")
		if err != nil {
			return nil, err
		}

		_, err = validateConfig(config, r.fs.list, r.ffmpeg)
		if err != nil {
			return nil, err
		}
	}

	err := r.setPlayoutPorts(t)
	if err != nil {
		return nil, err
	}

	t.command = t.config.CreateCommand()
	t.parser = r.ffmpeg.NewProcessParser(t.logger, t.String(), t.reference, t.config.LogPatterns)

	limitMode := "hard"
	if r.enableSoftLimit {
		limitMode = "soft"
	}

	ffmpeg, err := r.ffmpeg.New(ffmpeg.ProcessConfig{
		Binary:          t.config.Binary,
		Reconnect:       t.config.Reconnect,
		ReconnectDelay:  time.Duration(t.config.ReconnectDelay) * time.Second,
		StaleTimeout:    time.Duration(t.config.StaleTimeout) * time.Second,
		Timeout:         time.Duration(t.config.Timeout) * time.Second,
		LimitCPU:        t.config.LimitCPU,
		LimitMemory:     t.config.LimitMemory,
		LimitGPUUsage:   t.config.LimitGPU.Usage,
		LimitGPUEncoder: t.config.LimitGPU.Encoder,
		LimitGPUDecoder: t.config.LimitGPU.Decoder,
		LimitGPUMemory:  t.config.LimitGPU.Memory,
		LimitDuration:   time.Duration(t.config.LimitWaitFor) * time.Second,
		LimitLogRate:    t.config.LimitLogRate,
		LimitMode:       limitMode,
		Scheduler:       t.config.Scheduler,
		Args:            t.command,
		Parser:          t.parser,
		Logger:          t.logger,
		OnBeforeStart:   r.onBeforeStart(t.config.Clone()),
	})
	if err != nil {
		return nil, err
	}

	t.ffmpeg = ffmpeg

	r.events.Consume(t.parser, t.RewriteEvent)

	return t, nil
}

// onBeforeStart is a callback that gets called by a process before it will be started.
// It evalutes the dynamic placeholders in a process config and returns the resulting command line to the process.
func (r *restream) onBeforeStart(cfg *app.Config) func([]string) ([]string, error) {
	return func(args []string) ([]string, error) {
		selectedGPU := -1
		if r.enableSoftLimit {
			res, err := r.resources.Request(resources.Request{
				CPU:        cfg.LimitCPU,
				Memory:     cfg.LimitMemory,
				GPUUsage:   cfg.LimitGPU.Usage,
				GPUEncoder: cfg.LimitGPU.Encoder,
				GPUDecoder: cfg.LimitGPU.Decoder,
				GPUMemory:  cfg.LimitGPU.Memory,
			})
			if err != nil {
				return []string{}, err
			}

			selectedGPU = res.GPU
		} else {
			selectedGPU = 0
		}

		t, hasTask := r.tasks.LoadUnsafe(cfg.ProcessID())
		if !hasTask {
			return []string{}, fmt.Errorf("process with the ID '%s' not found", cfg.ProcessID())
		}

		t.SetHWDevice(selectedGPU)

		if selectedGPU == -1 && hasPlaceholder(cfg, r.replace, "hwdevice") {
			return []string{}, fmt.Errorf("no hwdevice found, either not available or no resources requested")
		}

		config, err := r.resolveStartConfig(r.tasks, cfg, fmt.Sprintf("%d", selectedGPU))
		if err != nil {
			return []string{}, err
		}

		_, err = validateConfig(config, r.fs.list, r.ffmpeg)
		if err != nil {
			return []string{}, err
		}

		// Keep the config of this start such that the inputs and outputs that ffmpeg
		// reports can be mapped to their IDs.
		t.SetStartConfig(config)

		return config.CreateCommand(), nil
	}
}

// resolveStartConfig returns a copy of the config with all placeholders and references resolved
// that have to be resolved at every process start. The static placeholders must have been resolved
// before. The references are resolved with the processes in tasks.
func (r *restream) resolveStartConfig(tasks *Storage, cfg *app.Config, hwdevice string) (*app.Config, error) {
	config := cfg.Clone()

	resolveAccessPlaceholders(config, r.replace)

	if err := r.resolveAddresses(tasks, config); err != nil {
		return nil, err
	}

	resolveDynamicPlaceholder(config, r.replace, map[string]string{
		"hwdevice": hwdevice,
	}, map[string]string{
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	})

	return config, nil
}

func (r *restream) compileCleanup(config *app.Config) (map[string][]rfs.Pattern, error) {
	patterns := map[string][]rfs.Pattern{}
	var err error = nil

	logger := r.logger.WithFields(log.Fields{
		"id":     config.ID,
		"domain": config.Domain,
		"zone":   zone.NormalizeID(config.Zone),
	})

	for _, output := range config.Output {
		for _, c := range output.Cleanup {
			name, path, found := strings.Cut(c.Pattern, ":")
			if !found {
				logger.Warn().WithField("pattern", c.Pattern).Log("invalid pattern, no prefix")
				err = fmt.Errorf("invalid pattern, no prefix: %s", c.Pattern)
				continue
			}

			if len(config.Domain) != 0 {
				path = "/" + filepath.Join(config.Domain, path)
			}

			// Support legacy names
			switch name {
			case "diskfs":
				name = "disk"
			case "memfs":
				name = "mem"
			}

			fstype := ""

			for _, fs := range r.fs.list {
				if fs.Name() != name {
					continue
				}

				fstype = fs.Type()

				break
			}

			if len(fstype) == 0 {
				logger.Warn().WithField("pattern", c.Pattern).Log("no filesystem with the name '%s' found", name)
				err = fmt.Errorf("no filesystem with the name '%s' found: %s", name, c.Pattern)
				continue
			}

			if fstype == "s3" {
				if glob.IsPattern(path) {
					logger.Warn().WithField("pattern", c.Pattern).Log("wildcards are not allowed for s3 filesystems")
					err = fmt.Errorf("wildcards are not allowed for s3 filesystems: %s", c.Pattern)
					continue
				}

				if c.MaxFiles != 0 || c.MaxFileAge != 0 {
					logger.Warn().WithField("pattern", c.Pattern).Log("cleanup filter rule are not allowed for s3 filesystems")
					err = fmt.Errorf("cleanup filter rules are not allowed for s3 filesystems: %s", c.Pattern)
					continue
				}
			}

			p := patterns[name]
			p = append(p, rfs.Pattern{
				Pattern:       path,
				MaxFiles:      c.MaxFiles,
				MaxFileAge:    time.Duration(c.MaxFileAge) * time.Second,
				PurgeOnDelete: c.PurgeOnDelete,
			})
			patterns[name] = p
		}
	}

	return patterns, err
}

func (r *restream) setCleanup(id app.ProcessID, patterns map[string][]rfs.Pattern) {
	for name, p := range patterns {
		for _, fs := range r.fs.list {
			if fs.Name() != name {
				continue
			}

			fs.UpdateCleanup(id.String(), p, true)

			break
		}
	}
}

func (r *restream) unsetCleanup(id app.ProcessID, purge bool) {
	for _, fs := range r.fs.list {
		fs.UpdateCleanup(id.String(), nil, purge)
	}
}

func (r *restream) setPlayoutPorts(task *task) error {
	r.unsetPlayoutPorts(task)

	task.playout = make(map[string]int)

	for i, input := range task.config.Input {
		if !strings.HasPrefix(input.Address, "avstream:") && !strings.HasPrefix(input.Address, "playout:") {
			continue
		}

		options := []string{}
		skip := false

		for _, o := range input.Options {
			if skip {
				continue
			}

			if o == "-playout_httpport" {
				skip = true
				continue
			}

			options = append(options, o)
		}

		if port, err := r.ffmpeg.GetPort(); err == nil {
			options = append(options, "-playout_httpport", strconv.Itoa(port))

			task.logger.WithFields(log.Fields{
				"port":  port,
				"input": input.ID,
			}).Debug().Log("Assinging playout port")

			task.playout[input.ID] = port
		} else if err != net.ErrNoPortrangerProvided {
			return err
		}

		input.Options = options
		task.config.Input[i] = input
	}

	return nil
}

func (r *restream) unsetPlayoutPorts(t *task) {
	if t.playout == nil {
		return
	}

	for _, port := range t.playout {
		r.ffmpeg.PutPort(port)
	}

	t.playout = nil
}

// validateConfig verifies a process config, whether the accessed files (read and write) can be accessed
// based on the provided filesystems and the ffmpeg validators. Returns an error if somethingis wrong,
// otherwise nil and whether there is a disk filesystem involved.
func validateConfig(config *app.Config, fss []rfs.Filesystem, ffmpeg ffmpeg.FFmpeg) (bool, error) {
	if len(config.Input) == 0 {
		return false, fmt.Errorf("at least one input must be defined for the process '%s': %w", config.ID, ErrInvalidProcessConfig)
	}

	var err error

	ids := map[string]bool{}

	for _, io := range config.Input {
		io.ID = strings.TrimSpace(io.ID)

		if len(io.ID) == 0 {
			return false, fmt.Errorf("empty input IDs are not allowed (process '%s': %w)", config.ID, ErrInvalidProcessConfig)
		}

		if _, found := ids[io.ID]; found {
			return false, fmt.Errorf("the input ID '%s' is already in use for the process '%s': %w", io.ID, config.ID, ErrInvalidProcessConfig)
		}

		ids[io.ID] = true

		io.Address = strings.TrimSpace(io.Address)

		if len(io.Address) == 0 {
			return false, fmt.Errorf("the address for input '#%s:%s' must not be empty: %w", config.ID, io.ID, ErrInvalidProcessConfig)
		}

		maxFails := 0
		for _, fs := range fss {
			basedir := "/"
			if fs.Type() == "disk" {
				basedir = fs.Metadata("base")
			}

			io.Address, err = validateInputAddress(io.Address, basedir, ffmpeg)
			if err != nil {
				maxFails++
			}
		}

		if maxFails == len(fss) {
			return false, fmt.Errorf("the address for input '#%s:%s' (%s) is invalid: %w", config.ID, io.ID, io.Address, err)
		}
	}

	if len(config.Output) == 0 {
		return false, fmt.Errorf("at least one output must be defined for the process '#%s': %w", config.ID, ErrInvalidProcessConfig)
	}

	ids = map[string]bool{}
	hasFiles := false

	for _, io := range config.Output {
		io.ID = strings.TrimSpace(io.ID)

		if len(io.ID) == 0 {
			return false, fmt.Errorf("empty output IDs are not allowed (process '%s'): %w", config.ID, ErrInvalidProcessConfig)
		}

		if _, found := ids[io.ID]; found {
			return false, fmt.Errorf("the output ID '%s' is already in use for the process '%s': %w", io.ID, config.ID, ErrInvalidProcessConfig)
		}

		ids[io.ID] = true

		io.Address = strings.TrimSpace(io.Address)

		if len(io.Address) == 0 {
			return false, fmt.Errorf("the address for output '#%s:%s' must not be empty: %w", config.ID, io.ID, ErrInvalidProcessConfig)
		}

		maxFails := 0
		for _, fs := range fss {
			basedir := "/"
			if fs.Type() == "disk" {
				basedir = fs.Metadata("base")
			}

			isFile := false
			io.Address, isFile, err = validateOutputAddress(io.Address, basedir, ffmpeg)
			if err != nil {
				maxFails++
			}

			if isFile {
				if fs.Type() == "disk" {
					hasFiles = true
				}

				// An address for the tee muxer can contain several files.
				for _, file := range outputFiles(io.Address) {
					dir := filepath.Dir(strings.TrimPrefix(file, basedir))
					fs.MkdirAll(dir, 0755)
				}
			}
		}

		if maxFails == len(fss) {
			return false, fmt.Errorf("the address for output '#%s:%s' is invalid: %w", config.ID, io.ID, err)
		}

	}

	return hasFiles, nil
}

// validateInputAddress checks whether the given input address is valid and is allowed to be used.
func validateInputAddress(address, _ string, ffmpeg ffmpeg.FFmpeg) (string, error) {
	if ok := url.HasScheme(address); ok {
		if err := url.Validate(address); err != nil {
			return address, err
		}
	}

	if !ffmpeg.ValidateInputAddress(address) {
		return address, fmt.Errorf("address is not allowed: %w", ErrInvalidProcessConfig)
	}

	return address, nil
}

// teeOptions matches the options in front of an address for the tee muxer.
var teeOptions = regexp.MustCompile(`^\[[^\]]*\]`)

// isTeeAddress returns whether the address is an address for the tee muxer.
func isTeeAddress(address string) bool {
	return strings.Contains(address, "|") || strings.HasPrefix(address, "[")
}

// outputFiles returns the paths of the files that a validated output address
// writes to. Devices are not included. An address for the tee muxer can contain
// several files.
func outputFiles(address string) []string {
	addresses := []string{address}
	if isTeeAddress(address) {
		addresses = strings.Split(address, "|")
	}

	files := []string{}

	for _, a := range addresses {
		a = teeOptions.ReplaceAllString(a, "")

		file, isFile := strings.CutPrefix(a, "file:")
		if !isFile || strings.HasPrefix(file, "/dev/") {
			continue
		}

		files = append(files, file)
	}

	return files
}

// validateOutputAddress checks whether the given output address is valid and is allowed to be used.
func validateOutputAddress(address, basedir string, ffmpeg ffmpeg.FFmpeg) (string, bool, error) {
	// If the address contains a "|" or it starts with a "[", then assume that it
	// is an address for the tee muxer.
	if isTeeAddress(address) {
		addresses := strings.Split(address, "|")

		isFile := false

		for i, a := range addresses {
			options := teeOptions.FindString(a)
			a = teeOptions.ReplaceAllString(a, "")

			va, file, err := validateOutputAddress(a, basedir, ffmpeg)
			if err != nil {
				return address, false, err
			}

			if file {
				isFile = true
			}

			addresses[i] = options + va
		}

		return strings.Join(addresses, "|"), isFile, nil
	}

	address = strings.TrimPrefix(address, "file:")

	if ok := url.HasScheme(address); ok {
		if err := url.Validate(address); err != nil {
			return address, false, err
		}

		if !ffmpeg.ValidateOutputAddress(address) {
			return address, false, fmt.Errorf("address is not allowed: %w", ErrInvalidProcessConfig)
		}

		return address, false, nil
	}

	if address == "-" {
		return "pipe:", false, nil
	}

	address = filepath.Clean(address)

	if !filepath.IsAbs(address) {
		address = filepath.Join(basedir, address)
	}

	if strings.HasPrefix(address, "/dev/") {
		if !ffmpeg.ValidateOutputAddress("file:" + address) {
			return address, false, fmt.Errorf("address is not allowed: %w", ErrInvalidProcessConfig)
		}

		return "file:" + address, false, nil
	}

	if !strings.HasPrefix(address, basedir) {
		return address, false, fmt.Errorf("%s is not inside of %s: %w", address, basedir, ErrInvalidProcessConfig)
	}

	if !ffmpeg.ValidateOutputAddress("file:" + address) {
		return address, false, fmt.Errorf("address is not allowed: %w", ErrInvalidProcessConfig)
	}

	return "file:" + address, true, nil
}

// resolveAddresses replaces the addresse reference from each input in a config with the actual address.
func (r *restream) resolveAddresses(tasks *Storage, config *app.Config) error {
	for i, input := range config.Input {
		// Resolve any references
		address, err := r.resolveAddress(tasks, config.ID, input.Address)
		if err != nil {
			return fmt.Errorf("reference error for '#%s:%s': %w", config.ID, input.ID, err)
		}

		input.Address = address

		config.Input[i] = input
	}

	return nil
}

// resolveAddress replaces the address reference with the actual address.
func (r *restream) resolveAddress(tasks *Storage, id, address string) (string, error) {
	matches, err := parseAddressReference(address)
	if err != nil {
		return address, err
	}

	// Address is not a reference
	if _, ok := matches["address"]; ok {
		return address, nil
	}

	if matches["id"] == id {
		return address, fmt.Errorf("self-reference is not allowed (%s): %w", address, ErrInvalidProcessConfig)
	}

	var t *task = nil

	tasks.Range(func(_ app.ProcessID, task *task) bool {
		if task.id == matches["id"] && task.domain == matches["domain"] {
			t = task
			return false
		}
		return true
	})

	if t == nil {
		return address, fmt.Errorf("unknown process '%s' in domain '%s' (%s): %w", matches["id"], matches["domain"], address, ErrInvalidProcessConfig)
	}

	teeOptions := regexp.MustCompile(`^\[[^\]]*\]`)

	// The outputs of the referenced process with its current credentials
	config := t.config.Clone()
	resolveAccessPlaceholders(config, r.replace)

	for _, x := range config.Output {
		if x.ID != matches["output"] {
			continue
		}

		// Check for non-tee output
		if !strings.Contains(x.Address, "|") && !strings.HasPrefix(x.Address, "[") {
			return r.rewrite.RewriteAddress(x.Address, t.config.Owner, rewrite.READ), nil
		}

		// Split tee output in its individual addresses

		addresses := strings.Split(x.Address, "|")
		if len(addresses) == 0 {
			return x.Address, nil
		}

		// Remove tee options
		for i, a := range addresses {
			addresses[i] = teeOptions.ReplaceAllString(a, "")
		}

		if len(matches["source"]) == 0 {
			return r.rewrite.RewriteAddress(addresses[0], t.config.Owner, rewrite.READ), nil
		}

		for _, a := range addresses {
			u, err := url.Parse(a)
			if err != nil {
				// Ignore invalid addresses
				continue
			}

			switch matches["source"] {
			case "hls":
				if (u.Scheme == "http" || u.Scheme == "https") && strings.HasSuffix(u.RawPath, ".m3u8") {
					return r.rewrite.RewriteAddress(a, t.config.Owner, rewrite.READ), nil
				}
			case "rtmp":
				if u.Scheme == "rtmp" {
					return r.rewrite.RewriteAddress(a, t.config.Owner, rewrite.READ), nil
				}
			case "srt":
				if u.Scheme == "srt" {
					return r.rewrite.RewriteAddress(a, t.config.Owner, rewrite.READ), nil
				}
			}
		}

		// If none of the sources matched, return the first address
		return r.rewrite.RewriteAddress(addresses[0], t.config.Owner, rewrite.READ), nil
	}

	return address, fmt.Errorf("the process '%s' in group '%s' has no outputs with the ID '%s' (%s): %w", matches["id"], matches["group"], matches["output"], address, ErrInvalidProcessConfig)
}

func parseAddressReference(address string) (map[string]string, error) {
	if len(address) == 0 {
		return nil, fmt.Errorf("empty address: %w", ErrInvalidProcessConfig)
	}

	if address[0] != '#' {
		return map[string]string{
			"address": address,
		}, nil
	}

	re := regexp.MustCompile(`:(output|domain|source)=(.+)`)

	results := map[string]string{}

	idEnd := -1
	value := address
	key := ""

	for {
		matches := re.FindStringSubmatchIndex(value)
		if matches == nil {
			break
		}

		if idEnd < 0 {
			idEnd = matches[2] - 1
		}

		if len(key) != 0 {
			results[key] = value[:matches[2]-1]
		}

		key = value[matches[2]:matches[3]]
		value = value[matches[4]:matches[5]]

		results[key] = value
	}

	if idEnd < 0 {
		return nil, fmt.Errorf("invalid format (%s): %w", address, ErrInvalidProcessConfig)
	}

	results["id"] = address[1:idEnd]

	return results, nil
}

func (r *restream) UpdateProcess(id app.ProcessID, config *app.Config, force bool) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}
	defer r.tasks.Unlock(id)

	err := r.updateProcess(task, config, force)

	if err != nil {
		return err
	}

	r.save()

	return nil
}

func (r *restream) updateProcess(task *task, config *app.Config, force bool) error {
	// If the new config has the same hash as the current config, do nothing.
	if !force && task.Equal(config) {
		return nil
	}

	t, err := r.createTask(config)
	if err != nil {
		return err
	}

	cleanupPatterns, err := r.compileCleanup(t.ResolvedConfig())
	if err != nil {
		return err
	}

	tid := t.ID()

	if !tid.Equal(task.ID()) {
		if r.tasks.Has(tid) {
			t.Destroy()
			return ErrProcessExists
		}
	}

	order := task.Order()
	if len(order) == 0 {
		t.Destroy()
		return ErrUnknownProcess
	}

	t.process.Order.Set(order)

	prevClaim := zone.ClaimFromConfig(task.Config())
	nextClaim := zone.ClaimFromConfig(config)

	if r.zones != nil {
		if err := r.zones.Acquire(prevClaim, nextClaim); err != nil {
			t.Destroy()
			return err
		}
	}

	if err := task.Stop("Updating process config"); err != nil {
		t.Destroy()

		// Restore the previous claim, regardless of the zone limits.
		if r.zones != nil {
			r.zones.Release(nextClaim)
			r.zones.Register(prevClaim)
		}

		return fmt.Errorf("stop process: %w", err)
	}

	// This would require a major version jump
	//t.process.CreatedAt = task.process.CreatedAt

	// Transfer the report history to the new process
	t.ImportParserReportHistory(task.ExportParserReportHistory())

	// Transfer the metadata to the new process
	t.ImportMetadata(task.ExportMetadata())

	r.unsetPlayoutPorts(task)

	r.tasks.LoadAndStore(tid, t)

	// Set the filesystem cleanup rules
	r.setCleanup(tid, cleanupPatterns)

	t.Restore()

	if !tid.Equal(task.ID()) {
		r.unsetCleanup(task.ID(), true)
		r.tasks.LoadAndDelete(task.ID())
	}

	task.Destroy()

	return nil
}

func (r *restream) GetProcessIDs(idpattern, refpattern, ownerpattern, domainpattern, zonepattern string) []app.ProcessID {
	var idglob glob.Glob = nil
	var refglob glob.Glob = nil
	var ownerglob glob.Glob = nil
	var domainglob glob.Glob = nil
	var zoneglob glob.Glob = nil

	if len(idpattern) != 0 {
		idglob, _ = glob.Compile(idpattern)
	}

	if len(refpattern) != 0 {
		refglob, _ = glob.Compile(refpattern)
	}

	if len(ownerpattern) != 0 {
		ownerglob, _ = glob.Compile(ownerpattern)
	}

	if len(domainpattern) != 0 {
		domainglob, _ = glob.Compile(domainpattern)
	}

	if len(zonepattern) != 0 {
		zoneglob, _ = glob.Compile(zonepattern)
	}

	var ids []app.ProcessID

	if idglob == nil && refglob == nil && ownerglob == nil && domainglob == nil && zoneglob == nil {
		ids = make([]app.ProcessID, 0, r.tasks.Size())

		r.tasks.Range(func(id app.ProcessID, t *task) bool {
			ids = append(ids, id)

			return true
		})
	} else {
		ids = []app.ProcessID{}

		r.tasks.Range(func(id app.ProcessID, t *task) bool {
			if !t.Match(idglob, refglob, ownerglob, domainglob, zoneglob) {
				return true
			}

			ids = append(ids, id)

			return true
		})
	}

	return ids
}

func (r *restream) GetProcess(id app.ProcessID) (*app.Process, error) {
	task, ok := r.tasks.LoadUnsafe(id)
	if !ok {
		return &app.Process{}, ErrUnknownProcess
	}

	return task.Process(), nil
}

func (r *restream) DeleteProcess(id app.ProcessID, purge bool) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}
	defer r.tasks.Unlock(id)

	err := r.deleteProcess(task, purge)

	if err != nil {
		return err
	}

	r.save()

	return nil
}

func (r *restream) deleteProcess(task *task, purge bool) error {
	if task.Order() != "stop" {
		return fmt.Errorf("the process with the ID '%s' is still running", task.String())
	}

	r.unsetPlayoutPorts(task)
	r.unsetCleanup(task.ID(), purge)

	r.tasks.LoadAndDelete(task.ID())

	r.releaseZone(zone.ClaimFromConfig(task.Config()))

	task.Destroy()

	return nil
}

func (r *restream) StartProcess(id app.ProcessID) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}
	defer r.tasks.Unlock(id)

	err := r.startProcess(task)

	if err != nil {
		return err
	}

	r.save()

	return nil
}

func (r *restream) startProcess(task *task) error {
	err := task.Start()
	if err != nil {
		return err
	}

	r.nProc++

	return nil
}

func (r *restream) StopProcess(id app.ProcessID) error {
	return r.StopProcessWithReason(id, "")
}

func (r *restream) StopProcessWithReason(id app.ProcessID, reason string) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}
	defer r.tasks.Unlock(id)

	err := r.stopProcess(task, reason)

	if err != nil {
		return err
	}

	r.save()

	return nil
}

func (r *restream) stopProcess(task *task, reason string) error {
	// TODO: aufpassen mit nProc und nil error. In task.Stop() noch einen error einführen, falls der process nicht läuft.
	err := task.Stop(reason)
	if err != nil {
		return err
	}

	r.nProc--

	return nil
}

func (r *restream) RestartProcess(id app.ProcessID) error {
	return r.RestartProcessWithReason(id, "")
}

func (r *restream) RestartProcessWithReason(id app.ProcessID, reason string) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}
	defer r.tasks.Unlock(id)

	return r.restartProcess(task, reason)
}

func (r *restream) restartProcess(task *task, reason string) error {
	task.Restart(reason)

	return nil
}

func (r *restream) ReloadProcess(id app.ProcessID) error {
	return r.ReloadProcessWithReason(id, "")
}

func (r *restream) ReloadProcessWithReason(id app.ProcessID, reason string) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}
	defer r.tasks.Unlock(id)

	err := r.reloadProcess(task, reason)

	if err != nil {
		return err
	}

	r.save()

	return nil
}

func (r *restream) reloadProcess(task *task, reason string) error {
	cleanupPatterns, err := r.compileCleanup(task.ResolvedConfig())
	if err != nil {
		return err
	}

	t, err := r.createTask(task.Config())
	if err != nil {
		return err
	}

	tid := t.ID()

	order := task.Order()
	if len(order) == 0 {
		t.Destroy()
		return ErrUnknownProcess
	}

	t.process.Order.Set(order)

	if err := task.Stop(reason); err != nil {
		t.Destroy()
		return fmt.Errorf("stop process: %w", err)
	}

	// Transfer the report history to the new process
	t.ImportParserReportHistory(task.ExportParserReportHistory())

	// Transfer the metadata to the new process
	t.ImportMetadata(task.ExportMetadata())

	r.unsetPlayoutPorts(task)

	r.tasks.LoadAndStore(tid, t)

	// Set the filesystem cleanup rules
	r.setCleanup(tid, cleanupPatterns)

	t.Restore()

	task.Destroy()

	return nil
}

func (r *restream) GetProcessState(id app.ProcessID) (*app.State, error) {
	state := &app.State{}

	task, ok := r.tasks.LoadUnsafe(id)
	if !ok {
		return state, ErrUnknownProcess
	}

	return task.State()
}

func (r *restream) GetProcessReport(id app.ProcessID) (*app.Report, error) {
	report := &app.Report{}

	task, ok := r.tasks.LoadUnsafe(id)
	if !ok {
		return report, ErrUnknownProcess
	}

	return task.Report()
}

func (r *restream) SetProcessReport(id app.ProcessID, report *app.Report) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}
	defer r.tasks.Unlock(id)

	return task.SetReport(report)
}

func (r *restream) SearchProcessLogHistory(idpattern, refpattern, state string, from, to *time.Time) []app.ReportHistorySearchResult {
	result := []app.ReportHistorySearchResult{}

	ids := r.GetProcessIDs(idpattern, refpattern, "", "", "")

	for _, id := range ids {
		task, ok := r.tasks.LoadUnsafe(id)
		if !ok {
			continue
		}

		presult := task.SearchReportHistory(state, from, to)
		result = append(result, presult...)
	}

	return result
}

func (r *restream) Probe(config *app.Config, timeout time.Duration) app.Probe {
	probe := app.Probe{}

	config = config.Clone()

	resolveStaticPlaceholders(config, r.replace)

	config, err := r.resolveStartConfig(r.tasks, config, "0")
	if err != nil {
		probe.Log = append(probe.Log, err.Error())
		return probe
	}

	_, err = validateConfig(config, r.fs.list, r.ffmpeg)
	if err != nil {
		probe.Log = append(probe.Log, err.Error())
		return probe
	}

	var command []string

	// Copy global options
	command = append(command, config.Options...)

	for _, input := range config.Input {
		// Add the resolved input to the process command
		command = append(command, input.Options...)
		command = append(command, "-i", input.Address)
	}

	logger := r.logger.WithComponent("ProcessProbe").WithFields(log.Fields{
		"id":        config.ID,
		"owner":     config.Owner,
		"reference": config.Reference,
		"domain":    config.Domain,
		"zone":      zone.NormalizeID(config.Zone),
	})

	prober := r.ffmpeg.NewProbeParser(logger)

	var wg sync.WaitGroup

	wg.Add(1)

	ffmpeg, err := r.ffmpeg.New(ffmpeg.ProcessConfig{
		Reconnect:      false,
		ReconnectDelay: 0,
		StaleTimeout:   timeout,
		Args:           command,
		Parser:         prober,
		Logger:         logger,
		OnExit: func(string) {
			wg.Done()
		},
	})

	if err != nil {
		probe.Log = append(probe.Log, err.Error())

		return probe
	}

	ffmpeg.Start()

	wg.Wait()

	p := prober.Probe()
	probe.UnmarshalProber(&p)

	return probe
}

func (r *restream) Skills() skills.Skills {
	return r.ffmpeg.Skills()
}

func (r *restream) ReloadSkills() error {
	return r.ffmpeg.ReloadSkills()
}

func (r *restream) GetPlayout(id app.ProcessID, inputid string) (string, error) {
	task, ok := r.tasks.LoadUnsafe(id)
	if !ok {
		return "", ErrUnknownProcess
	}

	port, ok := task.playout[inputid]
	if !ok {
		return "", fmt.Errorf("no playout for input ID '%s' and process '%s'", inputid, id)
	}

	return "127.0.0.1:" + strconv.Itoa(port), nil
}

func (r *restream) SetProcessMetadata(id app.ProcessID, key string, data interface{}) error {
	task, ok := r.tasks.LoadAndLock(id)
	if !ok {
		return ErrUnknownProcess
	}

	err := task.SetMetadata(key, data)

	r.tasks.Unlock(id)

	if err != nil {
		return err
	}

	r.save()

	return nil
}

func (r *restream) GetProcessMetadata(id app.ProcessID, key string) (interface{}, error) {
	task, ok := r.tasks.LoadUnsafe(id)
	if !ok {
		return nil, ErrUnknownProcess
	}

	return task.GetMetadata(key)
}

func (r *restream) SetMetadata(key string, data interface{}) error {
	r.lock.Lock()
	defer r.lock.Unlock()

	if len(key) == 0 {
		return ErrMetadataKeyRequired
	}

	if r.metadata == nil {
		r.metadata = make(map[string]interface{})
	}

	if data == nil {
		delete(r.metadata, key)
	} else {
		r.metadata[key] = data
	}

	if len(r.metadata) == 0 {
		r.metadata = nil
	}

	r.save()

	return nil
}

func (r *restream) GetMetadata(key string) (interface{}, error) {
	r.lock.RLock()
	defer r.lock.RUnlock()

	if len(key) == 0 {
		if len(r.metadata) == 0 {
			return nil, nil
		}

		return r.metadata, nil
	}

	data, ok := r.metadata[key]
	if !ok {
		return nil, ErrMetadataKeyNotFound
	}

	return data, nil
}

// resolveStaticPlaceholders replaces the placeholders in the config that don't change during the
// lifetime of a process. The config will be modified in place.
func resolveStaticPlaceholders(config *app.Config, r replace.Replacer) {
	vars := map[string]string{
		"processid": config.ID,
		"owner":     config.Owner,
		"reference": config.Reference,
		"domain":    config.Domain,
	}

	// Resolving the given inputs
	for i, input := range config.Input {
		// Replace any known placeholders
		input.ID = r.Replace(input.ID, "processid", config.ID, vars, config, "input")
		input.ID = r.Replace(input.ID, "domain", config.Domain, vars, config, "input")
		input.ID = r.Replace(input.ID, "reference", config.Reference, vars, config, "input")

		vars["inputid"] = input.ID

		input.Address = r.Replace(input.Address, "inputid", input.ID, vars, config, "input")
		input.Address = r.Replace(input.Address, "processid", config.ID, vars, config, "input")
		input.Address = r.Replace(input.Address, "domain", config.Domain, vars, config, "input")
		input.Address = r.Replace(input.Address, "reference", config.Reference, vars, config, "input")

		for j, option := range input.Options {
			// Replace any known placeholders
			option = r.Replace(option, "inputid", input.ID, vars, config, "input")
			option = r.Replace(option, "processid", config.ID, vars, config, "input")
			option = r.Replace(option, "domain", config.Domain, vars, config, "input")
			option = r.Replace(option, "reference", config.Reference, vars, config, "input")

			input.Options[j] = option
		}

		delete(vars, "inputid")

		config.Input[i] = input
	}

	// Resolving the given outputs
	for i, output := range config.Output {
		// Replace any known placeholders
		output.ID = r.Replace(output.ID, "processid", config.ID, vars, config, "output")
		output.ID = r.Replace(output.ID, "domain", config.Domain, vars, config, "output")
		output.ID = r.Replace(output.ID, "reference", config.Reference, vars, config, "output")

		vars["outputid"] = output.ID

		output.Address = r.Replace(output.Address, "outputid", output.ID, vars, config, "output")
		output.Address = r.Replace(output.Address, "processid", config.ID, vars, config, "output")
		output.Address = r.Replace(output.Address, "domain", config.Domain, vars, config, "output")
		output.Address = r.Replace(output.Address, "reference", config.Reference, vars, config, "output")

		for j, option := range output.Options {
			// Replace any known placeholders
			option = r.Replace(option, "outputid", output.ID, vars, config, "output")
			option = r.Replace(option, "processid", config.ID, vars, config, "output")
			option = r.Replace(option, "domain", config.Domain, vars, config, "output")
			option = r.Replace(option, "reference", config.Reference, vars, config, "output")

			output.Options[j] = option
		}

		for j, cleanup := range output.Cleanup {
			// Replace any known placeholders
			cleanup.Pattern = r.Replace(cleanup.Pattern, "outputid", output.ID, vars, config, "output")
			cleanup.Pattern = r.Replace(cleanup.Pattern, "processid", config.ID, vars, config, "output")
			cleanup.Pattern = r.Replace(cleanup.Pattern, "domain", config.Domain, vars, config, "output")
			cleanup.Pattern = r.Replace(cleanup.Pattern, "reference", config.Reference, vars, config, "output")

			output.Cleanup[j] = cleanup
		}

		delete(vars, "outputid")

		config.Output[i] = output
	}
}

// resolveAccessPlaceholders replaces the placeholders for accessing the filesystems, RTMP, and SRT. Their
// values contain the credentials of the owner of the process, which can be changed in the IAM anytime.
// They are replaced at every process start, such that a restart uses the current credentials. The static
// placeholders must have been replaced before. The config will be modified in place.
func resolveAccessPlaceholders(config *app.Config, r replace.Replacer) {
	vars := map[string]string{
		"processid": config.ID,
		"owner":     config.Owner,
		"reference": config.Reference,
		"domain":    config.Domain,
	}

	for i, option := range config.Options {
		option = r.Replace(option, "diskfs", "", vars, config, "global")
		option = r.Replace(option, "fs:*", "", vars, config, "global")

		config.Options[i] = option
	}

	for i, input := range config.Input {
		vars["inputid"] = input.ID

		input.Address = r.Replace(input.Address, "diskfs", "", vars, config, "input")
		input.Address = r.Replace(input.Address, "memfs", "", vars, config, "input")
		input.Address = r.Replace(input.Address, "fs:*", "", vars, config, "input")
		input.Address = r.Replace(input.Address, "rtmp", "", vars, config, "input")
		input.Address = r.Replace(input.Address, "srt", "", vars, config, "input")

		for j, option := range input.Options {
			option = r.Replace(option, "diskfs", "", vars, config, "input")
			option = r.Replace(option, "memfs", "", vars, config, "input")
			option = r.Replace(option, "fs:*", "", vars, config, "input")

			input.Options[j] = option
		}

		delete(vars, "inputid")

		config.Input[i] = input
	}

	for i, output := range config.Output {
		vars["outputid"] = output.ID

		output.Address = r.Replace(output.Address, "diskfs", "", vars, config, "output")
		output.Address = r.Replace(output.Address, "memfs", "", vars, config, "output")
		output.Address = r.Replace(output.Address, "fs:*", "", vars, config, "output")
		output.Address = r.Replace(output.Address, "rtmp", "", vars, config, "output")
		output.Address = r.Replace(output.Address, "srt", "", vars, config, "output")

		for j, option := range output.Options {
			option = r.Replace(option, "diskfs", "", vars, config, "output")
			option = r.Replace(option, "memfs", "", vars, config, "output")
			option = r.Replace(option, "fs:*", "", vars, config, "output")

			output.Options[j] = option
		}

		delete(vars, "outputid")

		config.Output[i] = output
	}
}

// resolveDynamicPlaceholder replaces placeholders in the config that should be replaced at process start.
// The config will be modified in place.
func resolveDynamicPlaceholder(config *app.Config, r replace.Replacer, values map[string]string, vars map[string]string) {
	placeholders := []string{"date", "hwdevice"}

	for i, option := range config.Options {
		for _, placeholder := range placeholders {
			option = r.Replace(option, placeholder, values[placeholder], vars, config, "global")
		}

		config.Options[i] = option
	}

	for i, input := range config.Input {
		for _, placeholder := range placeholders {
			input.Address = r.Replace(input.Address, placeholder, values[placeholder], vars, config, "input")
		}

		for j, option := range input.Options {
			for _, placeholder := range placeholders {
				option = r.Replace(option, placeholder, values[placeholder], vars, config, "input")
			}

			input.Options[j] = option
		}

		config.Input[i] = input
	}

	for i, output := range config.Output {
		for _, placeholder := range placeholders {
			output.Address = r.Replace(output.Address, placeholder, values[placeholder], vars, config, "output")
		}

		for j, option := range output.Options {
			for _, placeholder := range placeholders {
				option = r.Replace(option, placeholder, values[placeholder], vars, config, "output")
			}

			output.Options[j] = option
		}

		for j, cleanup := range output.Cleanup {
			for _, placeholder := range placeholders {
				cleanup.Pattern = r.Replace(cleanup.Pattern, placeholder, values[placeholder], vars, config, "output")
			}

			output.Cleanup[j] = cleanup
		}

		config.Output[i] = output
	}
}

// hasPlaceholder checks whether the config has the specified placeholder
func hasPlaceholder(config *app.Config, r replace.Replacer, placeholder string) bool {
	for _, option := range config.Options {
		if r.Has(option, placeholder) {
			return true
		}
	}

	for _, input := range config.Input {
		if r.Has(input.ID, placeholder) {
			return true
		}

		if r.Has(input.Address, placeholder) {
			return true
		}

		for _, option := range input.Options {
			if r.Has(option, placeholder) {
				return true
			}
		}
	}

	for _, output := range config.Output {
		if r.Has(output.ID, placeholder) {
			return true
		}

		if r.Has(output.Address, placeholder) {
			return true
		}

		for _, option := range output.Options {
			if r.Has(option, placeholder) {
				return true
			}
		}

		for _, cleanup := range output.Cleanup {
			if r.Has(cleanup.Pattern, placeholder) {
				return true
			}
		}
	}

	return false
}

func (r *restream) Validate(config *app.Config) error {
	cfg := config.Clone()

	resolveStaticPlaceholders(cfg, r.replace)

	cfg, err := r.resolveStartConfig(r.tasks, cfg, "0")
	if err != nil {
		return err
	}

	_, err = validateConfig(cfg, r.fs.list, r.ffmpeg)
	if err != nil {
		return err
	}

	return nil
}

func (r *restream) Events() (<-chan event.Event, event.CancelFunc, error) {
	ch, cancel := r.events.Subscribe()

	return ch, cancel, nil
}
