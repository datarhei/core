package monitor

import (
	"strings"
	"testing"

	"github.com/datarhei/core/v16/io/fs"
	"github.com/datarhei/core/v16/monitor/metric"

	"github.com/stretchr/testify/require"
)

func TestFilesystemCollectorAll(t *testing.T) {
	mem1, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)
	mem1.WriteFile("/a", []byte("1"))

	mem2, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)
	mem2.WriteFile("/a", []byte("22"))
	mem2.WriteFile("/b", []byte("22"))

	disk, err := fs.NewRootedDiskFilesystem(fs.RootedDiskConfig{Root: t.TempDir()})
	require.NoError(t, err)
	disk.WriteFile("/a", []byte("333"))
	disk.WriteFile("/b", []byte("333"))
	disk.WriteFile("/dir/c", []byte("333"))

	m := New(Config{})
	m.Register(NewFilesystemCollector(map[string]fs.Filesystem{
		"mem1": mem1,
		"mem2": mem2,
		"disk": disk,
		"none": nil,
	}))

	metrics := m.Collect([]metric.Pattern{
		metric.NewPattern("filesystem_limit"),
		metric.NewPattern("filesystem_usage"),
		metric.NewPattern("filesystem_files"),
	})

	expected := map[string][3]float64{
		"mem1": {-1, 1, 1},
		"mem2": {-1, 4, 2},
		"disk": {-1, 9, 3},
	}

	for name, e := range expected {
		require.Equal(t, e[0], metrics.Value("filesystem_limit", "name", name).Val(), name)
		require.Equal(t, e[1], metrics.Value("filesystem_usage", "name", name).Val(), name)
		require.Equal(t, e[2], metrics.Value("filesystem_files", "name", name).Val(), name)
	}

	require.Len(t, metrics.Values("filesystem_usage"), 3, strings.Join(metrics.Labels("filesystem_usage", "name"), ","))
}
