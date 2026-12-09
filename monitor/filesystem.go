package monitor

import (
	"sort"

	"github.com/datarhei/core/v16/io/fs"
	"github.com/datarhei/core/v16/monitor/metric"
)

type filesystemCollector struct {
	names      []string
	fss        map[string]fs.Filesystem
	limitDescr *metric.Description
	usageDescr *metric.Description
	filesDescr *metric.Description
}

// NewFilesystemCollector returns a collector for all the given filesystems, keyed by
// their name. There must only be one, because the monitor knows a collector by the
// names of its metrics.
func NewFilesystemCollector(fss map[string]fs.Filesystem) metric.Collector {
	c := &filesystemCollector{
		fss: map[string]fs.Filesystem{},
	}

	for name, fs := range fss {
		if fs == nil {
			continue
		}

		c.names = append(c.names, name)
		c.fss[name] = fs
	}

	sort.Strings(c.names)

	c.limitDescr = metric.NewDesc("filesystem_limit", "Total size of the filesystem in bytes, negative if unlimited", []string{"name"})
	c.usageDescr = metric.NewDesc("filesystem_usage", "Number of used bytes on the filesystem", []string{"name"})
	c.filesDescr = metric.NewDesc("filesystem_files", "Number of files on the filesystem (excluding directories)", []string{"name"})

	return c
}

func (c *filesystemCollector) Prefix() string {
	return "filesystem"
}

func (c *filesystemCollector) Describe() []*metric.Description {
	return []*metric.Description{
		c.limitDescr,
		c.usageDescr,
		c.filesDescr,
	}
}

func (c *filesystemCollector) Collect() metric.Metrics {
	metrics := metric.NewMetrics()

	for _, name := range c.names {
		fs := c.fss[name]

		size, limit := fs.Size()
		files := fs.Files()

		metrics.Add(metric.NewValue(c.limitDescr, float64(limit), name))
		metrics.Add(metric.NewValue(c.usageDescr, float64(size), name))
		metrics.Add(metric.NewValue(c.filesDescr, float64(files), name))
	}

	return metrics
}

func (c *filesystemCollector) Stop() {}
