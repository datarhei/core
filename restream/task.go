package restream

import (
	"maps"
	"sync/atomic"
	"time"

	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/ffmpeg/parse"
	"github.com/datarhei/core/v16/glob"
	"github.com/datarhei/core/v16/log"
	"github.com/datarhei/core/v16/process"
	"github.com/datarhei/core/v16/restream/app"
	"github.com/datarhei/core/v16/zone"
)

type task struct {
	readers   *atomic.Int64   // Number of concurrent readers
	id        string          // ID of the task/process
	owner     string          // Owner of the process
	domain    string          // Domain of the process
	reference string          // reference of the process
	zone      string          // Zone of the process, normalized
	process   *app.Process    // The process definition
	config    *app.Config     // Process config with replaced static placeholders
	command   []string        // The actual command parameter for ffmpeg
	ffmpeg    process.Process // The OS process
	parser    parse.Parser    // Parser for the OS process' output
	playout   map[string]int  // Port mapping to access playout API
	logger    log.Logger      // Logger
	hwdevice  *atomic.Int32   // Index of the GPU this task uses
	metadata  map[string]any  // Metadata of the process

	// Process config of the last start with all placeholders and references resolved, as
	// used for the command line
	startConfig *atomic.Pointer[app.Config]
}

func NewTask(process *app.Process, logger log.Logger) *task {
	t := &task{
		readers:   &atomic.Int64{},
		id:        process.ID,
		owner:     process.Owner,
		domain:    process.Domain,
		reference: process.Reference,
		zone:      zone.NormalizeID(process.Config.Zone),
		process:   process,
		config:    process.Config.Clone(),
		playout:   map[string]int{},
		logger:    logger,
		hwdevice:  &atomic.Int32{},
		metadata:  nil,

		startConfig: &atomic.Pointer[app.Config]{},
	}

	return t
}

func (t *task) ID() app.ProcessID {
	return app.ProcessID{
		ID:     t.id,
		Domain: t.domain,
	}
}

func (t *task) String() string {
	return t.ID().String()
}

// Restore restores the task's order
func (t *task) Restore() error {
	if t.process.Order.String() == "start" {
		err := t.ffmpeg.Start()
		if err != nil {
			return err
		}
	}

	return nil
}

func (t *task) Start() error {
	t.process.Order.Set("start")

	t.ffmpeg.Start()

	return nil
}

func (t *task) Stop(reason string) error {
	t.process.Order.Set("stop")

	t.ffmpeg.Stop(true, reason)

	return nil
}

// Kill stops a process without changing the tasks order
func (t *task) Kill(reason string) {
	t.ffmpeg.Stop(true, reason)
}

func (t *task) Restart(reason string) error {
	if t.process.Order.String() == "stop" {
		return nil
	}

	if t.ffmpeg != nil {
		t.ffmpeg.Stop(true, reason)
		t.ffmpeg.Start()
	}

	return nil
}

func (t *task) State() (*app.State, error) {
	state := &app.State{}

	status := t.ffmpeg.Status()

	state.Order = t.process.Order.String()
	state.State = status.State
	state.States.Marshal(status.States)
	state.Time = status.Time.Unix()
	state.Memory = status.Memory.Current
	state.CPU = status.CPU.Current / status.CPU.NCPU
	state.LimitMode = status.LimitMode
	state.Resources.CPU = app.ProcessUsageCPU{
		NCPU:         status.CPU.NCPU,
		Current:      status.CPU.Current,
		Average:      status.CPU.Average,
		Max:          status.CPU.Max,
		Limit:        status.CPU.Limit,
		IsThrottling: status.CPU.IsThrottling,
	}
	state.Resources.Memory = app.ProcessUsageMemory{
		Current: status.Memory.Current,
		Average: status.Memory.Average,
		Max:     status.Memory.Max,
		Limit:   status.Memory.Limit,
	}
	state.Resources.GPU = app.ProcessUsageGPU{
		Index: status.GPU.Index,
		Usage: app.ProcessUsageGPUUsage{
			Current: status.GPU.Usage.Current,
			Average: status.GPU.Usage.Average,
			Max:     status.GPU.Usage.Max,
			Limit:   status.GPU.Usage.Limit,
		},
		Encoder: app.ProcessUsageGPUUsage{
			Current: status.GPU.Encoder.Current,
			Average: status.GPU.Encoder.Average,
			Max:     status.GPU.Encoder.Max,
			Limit:   status.GPU.Encoder.Limit,
		},
		Decoder: app.ProcessUsageGPUUsage{
			Current: status.GPU.Decoder.Current,
			Average: status.GPU.Decoder.Average,
			Max:     status.GPU.Decoder.Max,
			Limit:   status.GPU.Decoder.Limit,
		},
		Memory: app.ProcessUsageGPUMemory{
			Current: status.GPU.Memory.Current,
			Average: status.GPU.Memory.Average,
			Max:     status.GPU.Memory.Max,
			Limit:   status.GPU.Memory.Limit,
		},
	}
	state.Duration = status.Duration.Round(10 * time.Millisecond).Seconds()
	state.Reconnect = -1
	state.Command = status.CommandArgs
	state.LastLog = t.parser.LastLogline()

	if status.Reconnect >= time.Duration(0) {
		state.Reconnect = status.Reconnect.Round(10 * time.Millisecond).Seconds()
	}

	progress := t.parser.Progress()
	state.Progress.UnmarshalParser(&progress)

	for i, io := range state.Progress.Input {
		state.Progress.Input[i].ID = t.inputID(io.URL)
	}

	for i, io := range state.Progress.Output {
		state.Progress.Output[i].ID = t.outputID(io.URL)
	}

	state.PID = status.PID

	return state, nil
}

func assignConfigID(progress []app.ProgressIO, config []app.ConfigIO) []app.ProgressIO {
	for i, p := range progress {
		for _, c := range config {
			if c.Address != p.URL {
				continue
			}

			progress[i].ID = c.ID

			break
		}
	}

	return progress
}

func (t *task) Report() (*app.Report, error) {
	report := &app.Report{}

	current := t.parser.Report()

	report.UnmarshalParser(&current)

	history := t.parser.ReportHistory()

	report.History = make([]app.ReportHistoryEntry, len(history))

	for i, h := range history {
		report.History[i].UnmarshalParser(&h)
		e := &report.History[i]

		for i, io := range e.Progress.Input {
			e.Progress.Input[i].ID = t.inputID(io.URL)
		}

		for i, io := range e.Progress.Output {
			e.Progress.Output[i].ID = t.outputID(io.URL)
		}
	}

	return report, nil
}

func (t *task) SetReport(report *app.Report) error {
	_, history := report.MarshalParser()

	t.parser.ImportReportHistory(history)

	return nil
}

func (t *task) SearchReportHistory(state string, from, to *time.Time) []app.ReportHistorySearchResult {
	result := []app.ReportHistorySearchResult{}

	presult := t.parser.SearchReportHistory(state, from, to)

	for _, f := range presult {
		result = append(result, app.ReportHistorySearchResult{
			ProcessID: t.id,
			Domain:    t.domain,
			Reference: t.reference,
			ExitState: f.ExitState,
			CreatedAt: f.CreatedAt,
			ExitedAt:  f.ExitedAt,
		})
	}

	return result
}

func (t *task) SetMetadata(key string, data interface{}) error {
	if len(key) == 0 {
		return ErrMetadataKeyRequired
	}

	if t.metadata == nil {
		t.metadata = make(map[string]interface{})
	}

	if data == nil {
		delete(t.metadata, key)
	} else {
		t.metadata[key] = data
	}

	if len(t.metadata) == 0 {
		t.metadata = nil
	}

	return nil
}

func (t *task) ImportMetadata(m map[string]interface{}) {
	t.metadata = m
}

func (t *task) GetMetadata(key string) (interface{}, error) {
	if len(key) == 0 {
		if t.metadata == nil {
			return nil, nil
		}

		return maps.Clone(t.metadata), nil
	}

	if t.metadata == nil {
		return nil, ErrMetadataKeyNotFound
	}

	data, ok := t.metadata[key]
	if !ok {
		return nil, ErrMetadataKeyNotFound
	}

	return data, nil
}

func (t *task) ExportMetadata() map[string]interface{} {
	return t.metadata
}

func (t *task) Limit(cpu, memory, gpu bool) bool {
	t.ffmpeg.Limit(cpu, memory, gpu)

	return true
}

// SetStartConfig sets the config of a process start, with all placeholders and references
// resolved. Its addresses are the ones that ffmpeg reports in its progress.
func (t *task) SetStartConfig(config *app.Config) {
	t.startConfig.Store(config)
}

// StartConfig returns the config of the last start, or nil if the process hasn't
// been started since it has been loaded or created.
func (t *task) StartConfig() *app.Config {
	return t.startConfig.Load()
}

// inputID returns the ID of the input with the address as reported by ffmpeg. The address
// is looked up in the config of the last start. If it's not there, e.g. for an entry in the
// report history from before a reload, it's looked up in the config of the task.
func (t *task) inputID(address string) string {
	if config := t.startConfig.Load(); config != nil {
		if id := config.InputIDFromAddress(address); len(id) != 0 {
			return id
		}
	}

	return t.config.InputIDFromAddress(address)
}

// outputID returns the ID of the output with the address as reported by ffmpeg, like inputID.
func (t *task) outputID(address string) string {
	if config := t.startConfig.Load(); config != nil {
		if id := config.OutputIDFromAddress(address); len(id) != 0 {
			return id
		}
	}

	return t.config.OutputIDFromAddress(address)
}

func (t *task) SetHWDevice(index int) {
	t.hwdevice.Store(int32(index))
}

func (t *task) GetHWDevice() int {
	return int(t.hwdevice.Load())
}

func (t *task) Equal(config *app.Config) bool {
	return t.process.Config.Equal(config)
}

func (t *task) ResolvedConfig() *app.Config {
	return t.config.Clone()
}

func (t *task) Config() *app.Config {
	return t.process.Config.Clone()
}

func (t *task) Destroy() {
	t.Stop("")

	t.parser.Destroy()
}

func (t *task) Match(id, reference, owner, domain, zone glob.Glob) bool {
	count := 0
	matches := 0

	if id != nil {
		count++
		if match := id.Match(t.id); match {
			matches++
		}
	}

	if reference != nil {
		count++
		if match := reference.Match(t.reference); match {
			matches++
		}
	}

	if owner != nil {
		count++
		if match := owner.Match(t.owner); match {
			matches++
		}
	}

	if domain != nil {
		count++
		if match := domain.Match(t.domain); match {
			matches++
		}
	}

	if zone != nil {
		count++
		if match := zone.Match(t.zone); match {
			matches++
		}
	}

	return count == matches
}

func (t *task) Process() *app.Process {
	return t.process.Clone()
}

func (t *task) Order() string {
	return t.process.Order.String()
}

func (t *task) ExportParserReportHistory() []parse.ReportHistoryEntry {
	return t.parser.ReportHistory()
}

func (t *task) ImportParserReportHistory(report []parse.ReportHistoryEntry) {
	t.parser.ImportReportHistory(report)
}

func (t *task) Events() (<-chan event.Event, event.CancelFunc, error) {
	return t.parser.Events()
}

func (t *task) RewriteEvent(e event.Event) event.Event {
	pe, ok := e.(*event.ProcessEvent)
	if !ok {
		return e
	}

	pe.ProcessID = t.process.ID
	pe.Domain = t.process.Domain

	if pe.Progress != nil {
		for i, io := range pe.Progress.Input {
			pe.Progress.Input[i].ID = t.inputID(io.URL)
			pe.Progress.Input[i].URL = ""
		}

		for i, io := range pe.Progress.Output {
			pe.Progress.Output[i].ID = t.outputID(io.URL)
			pe.Progress.Output[i].URL = ""
		}
	}

	return pe
}
