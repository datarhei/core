package node

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/datarhei/core/v16/config"
	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/http/client"
	"github.com/datarhei/core/v16/log"
	"github.com/datarhei/core/v16/restream/app"
)

type Media struct {
	available bool             // Whether filesystem events are available
	media     map[string]int64 // List of files and timestamp of when they have been last seen
	lock      sync.RWMutex     // Lock for the map
}

func (m *Media) update(name string, timestamp int64) {
	m.lock.Lock()
	defer m.lock.Unlock()

	m.media[name] = timestamp
}

func (m *Media) remove(name string) {
	m.lock.Lock()
	defer m.lock.Unlock()

	delete(m.media, name)
}

// set replaces the list of files. If files are given, the time of their last modification is used.
// Otherwise, all names get the same timestamp. This is the case for older nodes.
func (m *Media) set(names []string, files []api.MediaEventFile, timestamp int64) {
	media := map[string]int64{}

	if len(files) != 0 {
		for _, f := range files {
			media[f.Name] = f.Timestamp
		}
	} else {
		for _, n := range names {
			media[n] = timestamp
		}
	}

	m.lock.Lock()
	defer m.lock.Unlock()

	m.media = media
}

func (m *Media) get(name string) (int64, bool) {
	m.lock.RLock()
	defer m.lock.RUnlock()

	ts, ok := m.media[name]

	return ts, ok
}

func (m *Media) list() []string {
	m.lock.RLock()
	defer m.lock.RUnlock()

	names := make([]string, 0, len(m.media))

	for name := range m.media {
		names = append(names, name)
	}

	return names
}

type Core struct {
	id string

	client       client.RestClient
	clientErr    error
	clientCtx    context.Context
	clientCancel context.CancelFunc

	lock sync.RWMutex

	cancel context.CancelFunc

	address string
	config  *config.Config

	secure      bool
	httpAddress *url.URL
	hasRTMP     bool
	rtmpAddress *url.URL
	hasSRT      bool
	srtAddress  *url.URL

	media     map[string]*Media
	mediaLock sync.RWMutex

	events struct {
		log     *event.PubSub
		process *event.PubSub
	}

	logger log.Logger
}

var ErrNoPeer = errors.New("not connected to the core API: client not available")

func NewCore(id string, logger log.Logger) *Core {
	core := &Core{
		id:     id,
		logger: logger,
		media:  map[string]*Media{},
	}

	core.events.log = event.NewPubSub()
	core.events.process = event.NewPubSub()

	if core.logger == nil {
		core.logger = log.New("")
	}

	ctx, cancel := context.WithCancel(context.Background())
	core.cancel = cancel

	go core.reconnect(ctx, time.Second)

	return core
}

func (n *Core) SetEssentials(address string, config *config.Config) {
	n.lock.Lock()
	defer n.lock.Unlock()

	if n.address != address {
		n.address = address
		n.disconnect() // force reconnet
	}

	if config != nil {
		if n.config == nil {
			n.config = config
			n.disconnect() // force reconnect
		}

		if n.config != nil && n.config.UpdatedAt != config.UpdatedAt {
			n.config = config
			n.disconnect() // force reconnect
		}
	}
}

func (n *Core) reconnect(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			err := n.connect()

			n.lock.Lock()
			n.clientErr = err
			n.lock.Unlock()
		}
	}
}

func (n *Core) Stop() {
	n.lock.Lock()
	defer n.lock.Unlock()

	if n.cancel == nil {
		return
	}

	n.cancel()
	n.cancel = nil

	n.events.process.Close()
	n.events.log.Close()

	n.disconnect()
}

func (n *Core) Reconnect() {
	n.lock.Lock()
	defer n.lock.Unlock()

	n.disconnect()
}

func (n *Core) disconnect() {
	if n.clientCancel != nil {
		n.clientCancel()
		n.clientCancel = nil
	}

	n.client = nil
}

func (n *Core) connect() error {
	n.lock.Lock()

	if n.client != nil {
		n.lock.Unlock()
		return nil
	}

	if len(n.address) == 0 {
		n.lock.Unlock()
		return fmt.Errorf("no address provided")
	}

	if n.config == nil {
		n.lock.Unlock()
		return fmt.Errorf("config not available")
	}

	address := n.address
	config := n.config.Clone()

	n.lock.Unlock()

	u, err := url.Parse(address)
	if err != nil {
		return fmt.Errorf("invalid address (%s): %w", address, err)
	}

	secure := strings.HasPrefix(config.Address, "https://")

	nodehost, _, err := net.SplitHostPort(u.Host)
	if err != nil {
		return fmt.Errorf("invalid address (%s): %w", u.Host, err)
	}

	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 10
	tr.IdleConnTimeout = 30 * time.Second

	client, err := client.New(client.Config{
		Address: u.String(),
		Client: &http.Client{
			Transport: tr,
			Timeout:   0,
		},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		return fmt.Errorf("creating client failed (%s): %w", address, err)
	}

	httpAddress := u
	hasRTMP := false
	rtmpAddress := &url.URL{}

	if config.RTMP.Enable {
		hasRTMP = true
		rtmpAddress.Scheme = "rtmp"

		isHostIP := net.ParseIP(nodehost) != nil

		address := config.RTMP.Address
		if secure && config.RTMP.EnableTLS && !isHostIP {
			address = config.RTMP.AddressTLS
			rtmpAddress.Scheme = "rtmps"
		}

		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return fmt.Errorf("invalid rtmp address '%s': %w", address, err)
		}

		if len(host) == 0 {
			rtmpAddress.Host = net.JoinHostPort(nodehost, port)
		} else {
			rtmpAddress.Host = net.JoinHostPort(host, port)
		}

		rtmpAddress = rtmpAddress.JoinPath(n.config.RTMP.App)
	}

	hasSRT := false
	srtAddress := &url.URL{}

	if config.SRT.Enable {
		hasSRT = true
		srtAddress.Scheme = "srt"

		host, port, err := net.SplitHostPort(config.SRT.Address)
		if err != nil {
			return fmt.Errorf("invalid srt address '%s': %w", config.SRT.Address, err)
		}

		if len(host) == 0 {
			srtAddress.Host = net.JoinHostPort(nodehost, port)
		} else {
			srtAddress.Host = net.JoinHostPort(host, port)
		}

		v := url.Values{}

		v.Set("mode", "caller")
		if len(config.SRT.Passphrase) != 0 {
			v.Set("passphrase", config.SRT.Passphrase)
		}

		srtAddress.RawQuery = v.Encode()
	}

	n.lock.Lock()

	n.secure = secure
	n.httpAddress = httpAddress
	n.hasRTMP = hasRTMP
	n.rtmpAddress = rtmpAddress
	n.hasSRT = hasSRT
	n.srtAddress = srtAddress
	n.client = client

	ctx, cancel := context.WithCancel(context.Background())
	n.clientCtx = ctx
	n.clientCancel = cancel

	go n.mediaEvents(ctx, "mem")
	go n.mediaEvents(ctx, "disk")
	go n.mediaEvents(ctx, "rtmp")
	go n.mediaEvents(ctx, "srt")

	go n.logEvents(ctx)
	go n.processEvents(ctx)

	n.lock.Unlock()

	return nil
}

func (n *Core) mediaEvents(ctx context.Context, storage string) {
	defer func() {
		n.logger.Warn().WithField("source", storage).Log("Disconnected from event source")
	}()

	m := &Media{}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		n.lock.RLock()
		client := n.client
		n.lock.RUnlock()

		if client == nil {
			n.logger.Error().WithField("source", storage).Log("Failed to connect to event source, client not connected")
			time.Sleep(5 * time.Second)
			continue
		}

		ch, err := client.MediaEvents(ctx, storage, "/**")
		if err != nil {
			m.available = false
			m.media = map[string]int64{}

			n.mediaLock.Lock()
			n.media[storage] = m
			n.mediaLock.Unlock()

			n.logger.Error().WithField("source", storage).WithError(err).Log("Failed to connect to event source")
			time.Sleep(5 * time.Second)
			continue
		}

		n.logger.Info().WithField("source", storage).Log("Connected to event source")

		m.available = true
		m.media = map[string]int64{}
		n.mediaLock.Lock()
		n.media[storage] = m
		n.mediaLock.Unlock()

	innerloop:
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-ch:
				if !ok {
					break innerloop
				}
				switch e.Action {
				case "update", "create":
					m.update(e.Name, e.Timestamp)
				case "remove":
					m.remove(e.Name)
				case "list":
					m.set(e.Names, e.Files, e.Timestamp)
				}
			}
		}

		n.logger.Info().WithField("source", storage).Log("Reconnecting to event source")
		time.Sleep(5 * time.Second)
	}
}

type CoreAbout struct {
	ID          string
	Name        string
	Address     string
	State       string
	Error       error
	CreatedAt   time.Time
	Uptime      time.Duration
	LastContact time.Time
	Latency     time.Duration
	Version     CoreVersion
}

type CoreVersion struct {
	Number   string
	Commit   string
	Branch   string
	Build    time.Time
	Arch     string
	Compiler string
}

func (n *Core) About() (CoreAbout, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return CoreAbout{}, ErrNoPeer
	}

	about, err := client.About(false)
	if err != nil {
		return CoreAbout{}, err
	}

	cabout := CoreAbout{
		ID:      about.ID,
		Name:    about.Name,
		Address: n.address,
		Error:   n.clientErr,
		Version: CoreVersion{
			Number:   about.Version.Number,
			Commit:   about.Version.Commit,
			Branch:   about.Version.Branch,
			Arch:     about.Version.Arch,
			Compiler: about.Version.Compiler,
		},
	}

	createdAt, err := time.Parse(time.RFC3339, about.CreatedAt)
	if err != nil {
		createdAt = time.Now()
	}

	cabout.CreatedAt = createdAt
	cabout.Uptime = time.Since(createdAt)

	build, err := time.Parse(time.RFC3339, about.Version.Build)
	if err != nil {
		build = time.Time{}
	}

	cabout.Version.Build = build

	return cabout, nil
}

func (n *Core) ProcessAdd(config *app.Config, metadata map[string]interface{}) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.ProcessAdd(config, metadata)
}

func (n *Core) ProcessCommand(id app.ProcessID, command, reason string) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.ProcessCommand(id, command, reason)
}

func (n *Core) getClient() (client.RestClient, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return nil, ErrNoPeer
	}

	return client, nil
}

func (n *Core) PlayoutStatus(id app.ProcessID, inputid string) (api.PlayoutStatus, error) {
	client, err := n.getClient()
	if err != nil {
		return api.PlayoutStatus{}, err
	}

	return client.PlayoutStatus(id, inputid)
}

func (n *Core) PlayoutKeyframe(id app.ProcessID, inputid, name string) ([]byte, error) {
	client, err := n.getClient()
	if err != nil {
		return nil, err
	}

	return client.PlayoutKeyframe(id, inputid, name)
}

func (n *Core) PlayoutErrorframeEncode(id app.ProcessID, inputid string) error {
	client, err := n.getClient()
	if err != nil {
		return err
	}

	return client.PlayoutErrorframeEncode(id, inputid)
}

func (n *Core) PlayoutSetErrorframe(id app.ProcessID, inputid, name string, data io.Reader) error {
	client, err := n.getClient()
	if err != nil {
		return err
	}

	return client.PlayoutSetErrorframe(id, inputid, name, data)
}

func (n *Core) PlayoutReopenInput(id app.ProcessID, inputid string) error {
	client, err := n.getClient()
	if err != nil {
		return err
	}

	return client.PlayoutReopenInput(id, inputid)
}

func (n *Core) PlayoutLoop(id app.ProcessID, inputid string, command api.PlayoutLoopCommand) error {
	client, err := n.getClient()
	if err != nil {
		return err
	}

	return client.PlayoutLoop(id, inputid, command)
}

func (n *Core) ProcessDelete(id app.ProcessID, purge bool) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.ProcessDelete(id, purge)
}

func (n *Core) ProcessUpdate(id app.ProcessID, config *app.Config, metadata map[string]any, force bool) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.ProcessUpdate(id, config, metadata, force)
}

func (n *Core) ProcessReportSet(id app.ProcessID, report *app.Report) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.ProcessReportSet(id, report)
}

func (n *Core) ProcessProbe(id app.ProcessID) (api.Probe, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		probe := api.Probe{
			Log: []string{fmt.Sprintf("the node %s where the process %s resides, is not connected", n.id, id.String())},
		}
		return probe, ErrNoPeer
	}

	probe, err := client.ProcessProbe(id)

	probe.Log = append([]string{fmt.Sprintf("probed on node: %s", n.id)}, probe.Log...)

	return probe, err
}

func (n *Core) ProcessProbeConfig(config *app.Config) (api.Probe, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		probe := api.Probe{
			Log: []string{fmt.Sprintf("the node %s where the process config should be probed, is not connected", n.id)},
		}
		return probe, ErrNoPeer
	}

	probe, err := client.ProcessProbeConfig(config)

	probe.Log = append([]string{fmt.Sprintf("probed on node: %s", n.id)}, probe.Log...)

	return probe, err
}

func (n *Core) ProcessValidateConfig(config *app.Config) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.ProcessValidateConfig(config)
}

func (n *Core) ProcessGet(id app.ProcessID, filter []string) (api.Process, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return api.Process{}, ErrNoPeer
	}

	return client.Process(id, filter)
}

func (n *Core) ProcessList(options client.ProcessListOptions) ([]api.Process, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return nil, ErrNoPeer
	}

	return client.ProcessList(options)
}

func (n *Core) FilesystemList(storage, pattern string) ([]api.FileInfo, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return nil, ErrNoPeer
	}

	files, err := client.FilesystemList(storage, pattern, "", "")
	if err != nil {
		return nil, err
	}

	for i := range files {
		files[i].CoreID = n.id
	}

	return files, nil
}

func (n *Core) FilesystemDeleteFile(storage, path string) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.FilesystemDeleteFile(storage, path)
}

func (n *Core) FilesystemPutFile(storage, path string, data io.Reader) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.FilesystemAddFile(storage, path, data)
}

func (n *Core) FilesystemGetFileInfo(storage, path string) (int64, time.Time, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return 0, time.Time{}, ErrNoPeer
	}

	info, err := client.FilesystemList(storage, path, "", "")
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("file not found: %w", err)
	}

	if len(info) != 1 {
		return 0, time.Time{}, fmt.Errorf("ambigous result")
	}

	return info[0].Size, time.Unix(info[0].LastMod, 0), nil
}

func (n *Core) FilesystemGetFile(storage, path string, offset int64) (io.ReadCloser, error) {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return nil, ErrNoPeer
	}

	return client.FilesystemGetFileOffset(storage, path, offset)
}

func (n *Core) FilesystemOperation(operation, dst, src string, ratelimit uint64) error {
	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return ErrNoPeer
	}

	return client.FilesystemOperation(operation, dst, src, ratelimit)
}

type NodeFiles struct {
	ID         string
	Files      []string
	LastUpdate time.Time
}

func (n *Core) MediaList() NodeFiles {
	files := NodeFiles{
		ID:         n.id,
		Files:      []string{},
		LastUpdate: time.Now(),
	}

	prefixes := []string{}

	n.mediaLock.RLock()
	for prefix := range n.media {
		prefixes = append(prefixes, prefix)
	}
	n.mediaLock.RUnlock()

	for _, prefix := range prefixes {
		n.mediaLock.RLock()
		m, ok := n.media[prefix]
		n.mediaLock.RUnlock()

		if !ok {
			continue
		}

		list := m.list()
		for _, name := range list {
			files.Files = append(files.Files, prefix+":"+name)
		}
	}

	return files
}

func cloneURL(src *url.URL) *url.URL {
	dst := &url.URL{
		Scheme:      src.Scheme,
		Opaque:      src.Opaque,
		User:        nil,
		Host:        src.Host,
		Path:        src.Path,
		RawPath:     src.RawPath,
		OmitHost:    src.OmitHost,
		ForceQuery:  src.ForceQuery,
		RawQuery:    src.RawQuery,
		Fragment:    src.Fragment,
		RawFragment: src.RawFragment,
	}

	if src.User != nil {
		username := src.User.Username()
		password, ok := src.User.Password()

		if ok {
			dst.User = url.UserPassword(username, password)
		} else {
			dst.User = url.User(username)
		}
	}

	return dst
}

func (n *Core) MediaGetURL(prefix, path string) (*url.URL, error) {
	var u *url.URL

	switch prefix {
	case "mem":
		u = cloneURL(n.httpAddress)
		u = u.JoinPath("memfs", path)
	case "disk":
		u = cloneURL(n.httpAddress)
		u = u.JoinPath(path)
	case "rtmp":
		u = cloneURL(n.rtmpAddress)
		u = u.JoinPath(path)
	case "srt":
		u = cloneURL(n.srtAddress)
	default:
		return nil, fmt.Errorf("unknown prefix")
	}

	return u, nil
}

func (n *Core) MediaGetInfo(prefix, path string) (int64, time.Time, error) {
	n.mediaLock.RLock()
	m, ok := n.media[prefix]
	n.mediaLock.RUnlock()

	if ok && m.available {
		lastmod, ok := m.get(path)
		if !ok {
			return 0, time.Time{}, fmt.Errorf("media not found")
		}

		return 0, time.UnixMilli(lastmod), nil
	}

	if prefix == "disk" || prefix == "mem" {
		return n.FilesystemGetFileInfo(prefix, path)
	}

	if prefix != "rtmp" && prefix != "srt" {
		return 0, time.Time{}, fmt.Errorf("unknown prefix: %s", prefix)
	}

	n.lock.RLock()
	client := n.client
	n.lock.RUnlock()

	if client == nil {
		return 0, time.Time{}, ErrNoPeer
	}

	if prefix == "rtmp" {
		files, err := n.client.RTMPChannels()
		if err != nil {
			return 0, time.Time{}, err
		}

		for _, file := range files {
			if path == file.Name {
				return 0, time.Now(), nil
			}
		}

		return 0, time.Time{}, fmt.Errorf("media not found")
	}

	if prefix == "srt" {
		files, err := n.client.SRTChannels()
		if err != nil {
			return 0, time.Time{}, err
		}

		for _, file := range files {
			if path == file.Name {
				return 0, time.Now(), nil
			}
		}

		return 0, time.Time{}, fmt.Errorf("media not found")
	}

	return 0, time.Time{}, fmt.Errorf("unknown prefix: %s", prefix)
}

type Process struct {
	NodeID    string
	Order     string
	State     string
	Resources ProcessResources
	Runtime   time.Duration
	UpdatedAt time.Time
	Config    *app.Config
	Metadata  map[string]interface{}
}

type ProcessResources struct {
	CPU        float64 // Current CPU load of this process, 0-100*ncpu
	Mem        uint64  // Currently consumed memory of this process in bytes
	GPU        ProcessGPUResources
	Throttling bool
}

type ProcessGPUResources struct {
	Index   int     // GPU number
	Usage   float64 // Current GPU load, 0-100
	Encoder float64 // Current GPU encoder load, 0-100
	Decoder float64 // Current GPU decoder load, 0-100
	Mem     uint64  // Currently consumed GPU memory of this process in bytes
}

func (p *ProcessResources) Marshal(a *api.ProcessUsage) {
	p.Throttling = a.CPU.IsThrottling

	if x, err := a.CPU.Current.Float64(); err == nil {
		p.CPU = x
	} else {
		p.CPU = 0
	}

	p.Mem = a.Memory.Current

	if x, err := a.GPU.Usage.Current.Float64(); err == nil {
		p.GPU.Usage = x
	} else {
		p.GPU.Usage = 0
	}

	if x, err := a.GPU.Encoder.Current.Float64(); err == nil {
		p.GPU.Encoder = x
	} else {
		p.GPU.Encoder = 0
	}

	if x, err := a.GPU.Decoder.Current.Float64(); err == nil {
		p.GPU.Decoder = x
	} else {
		p.GPU.Decoder = 0
	}

	p.GPU.Mem = a.GPU.Memory.Current
	p.GPU.Index = a.GPU.Index
}

func (n *Core) ClusterProcessList() ([]Process, error) {
	list, err := n.ProcessList(client.ProcessListOptions{
		Filter: []string{"config", "state", "metadata"},
	})
	if err != nil {
		return nil, err
	}

	nodeid := n.id

	processes := []Process{}

	for _, p := range list {
		if p.State == nil {
			p.State = &api.ProcessState{}
		}

		if p.Config == nil {
			p.Config = &api.ProcessConfig{}
		}

		process := Process{
			NodeID:    nodeid,
			Order:     p.State.Order,
			State:     p.State.State,
			Runtime:   time.Duration(p.State.Runtime) * time.Second,
			UpdatedAt: time.Unix(p.UpdatedAt, 0),
		}

		process.Resources.Marshal(&p.State.Resources)

		config, _ := p.Config.Marshal()

		process.Config = config
		if p.Metadata != nil {
			process.Metadata = p.Metadata.(map[string]interface{})
		}

		processes = append(processes, process)
	}

	return processes, nil
}

func (n *Core) logEvents(ctx context.Context) {
	defer func() {
		n.logger.Warn().WithField("source", "log").Log("Disconnected from event source")
	}()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		n.lock.RLock()
		client := n.client
		n.lock.RUnlock()

		if client == nil {
			n.logger.Error().WithField("source", "log").Log("Failed to connect to event source, client not connected")
			time.Sleep(5 * time.Second)
			continue
		}

		ch, err := client.LogEvents(ctx, api.LogEventFilters{})
		if err != nil {
			n.logger.Error().WithField("source", "log").WithError(err).Log("Failed to connect to event source")
			time.Sleep(5 * time.Second)
			continue
		}

		n.logger.Info().WithField("source", "log").Log("Connected to event source")

	innerloop:
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-ch:
				if !ok {
					break innerloop
				}

				n.events.log.Publish(&e)
			}
		}

		n.logger.Info().WithField("source", "log").Log("Reconnecting to event source")
		time.Sleep(5 * time.Second)
	}
}

func (n *Core) LogEventsSource() event.EventSource {
	return n.events.log.EventSource()
}

func (n *Core) processEvents(ctx context.Context) {
	defer func() {
		n.logger.Warn().WithField("source", "process").Log("Disconnected from event source")
	}()

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		n.lock.RLock()
		client := n.client
		n.lock.RUnlock()

		if client == nil {
			n.logger.Error().WithField("source", "process").Log("Failed to connect to event source, client not connected")
			time.Sleep(5 * time.Second)
			continue
		}

		ch, err := client.ProcessEvents(ctx, api.ProcessEventFilters{})
		if err != nil {
			n.logger.Error().WithField("source", "process").WithError(err).Log("Failed to connect to event source")
			time.Sleep(5 * time.Second)
			continue
		}

		n.logger.Info().WithField("source", "process").Log("Connected to event source")

	innerloop:
		for {
			select {
			case <-ctx.Done():
				return
			case e, ok := <-ch:
				if !ok {
					break innerloop
				}

				n.events.process.Publish(&e)
			}
		}

		n.logger.Info().WithField("source", "process").Log("Reconnecting to event source")
		time.Sleep(5 * time.Second)
	}
}

func (n *Core) ProcessEventsSource() event.EventSource {
	return n.events.process.EventSource()
}
