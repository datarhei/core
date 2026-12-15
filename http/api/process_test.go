package api

import (
	"testing"

	"github.com/datarhei/core/v16/encoding/json"
	"github.com/datarhei/core/v16/restream/app"

	"github.com/stretchr/testify/require"
)

func TestProcessUsageCPU(t *testing.T) {
	original := app.ProcessUsageCPU{
		NCPU:         1.5,
		Current:      0.7,
		Average:      0.9,
		Max:          1.3,
		Limit:        100,
		IsThrottling: true,
	}

	p := ProcessUsageCPU{}
	p.Unmarshal(&original)
	restored := p.Marshal()

	require.Equal(t, original, restored)
}

func TestProcessUsageMemory(t *testing.T) {
	original := app.ProcessUsageMemory{
		Current: 100,
		Average: 72,
		Max:     150,
		Limit:   200,
	}

	p := ProcessUsageMemory{}
	p.Unmarshal(&original)
	restored := p.Marshal()

	require.Equal(t, original, restored)
}

func TestProcessUsage(t *testing.T) {
	original := app.ProcessUsage{
		CPU: app.ProcessUsageCPU{
			NCPU:         1.5,
			Current:      0.7,
			Average:      0.9,
			Max:          1.3,
			Limit:        100,
			IsThrottling: true,
		},
		Memory: app.ProcessUsageMemory{
			Current: 100,
			Average: 72,
			Max:     150,
			Limit:   200,
		},
		GPU: app.ProcessUsageGPU{
			Index: 3,
			Memory: app.ProcessUsageGPUMemory{
				Current: 48,
				Average: 43,
				Max:     88,
				Limit:   34,
			},
			Usage: app.ProcessUsageGPUUsage{
				Current: 47,
				Average: 22,
				Max:     90,
				Limit:   80,
			},
			Encoder: app.ProcessUsageGPUUsage{
				Current: 48,
				Average: 46,
				Max:     74,
				Limit:   46,
			},
			Decoder: app.ProcessUsageGPUUsage{
				Current: 21,
				Average: 42,
				Max:     30,
				Limit:   99,
			},
		},
	}

	p := ProcessUsage{}
	p.Unmarshal(&original)
	restored := p.Marshal()

	require.Equal(t, original, restored)
}

func TestProcessConfig(t *testing.T) {
	original := app.Config{
		ID:        "foobar",
		Reference: "none",
		Owner:     "me",
		Domain:    "all",
		Input: []app.ConfigIO{
			{
				ID:      "in",
				Address: "example_in",
				Options: []string{"io1", "io2"},
			},
		},
		Output: []app.ConfigIO{
			{
				ID:      "out",
				Address: "example_out",
				Options: []string{"oo1", "oo2", "oo3"},
				Cleanup: []app.ConfigIOCleanup{
					{
						Pattern:       "xxxx",
						MaxFiles:      5,
						MaxFileAge:    100,
						PurgeOnDelete: true,
					},
				},
			},
		},
		Options:        []string{"o1", "o2", "o3"},
		Reconnect:      true,
		ReconnectDelay: 20,
		Autostart:      true,
		StaleTimeout:   50,
		Timeout:        60,
		Scheduler:      "xxx",
		LogPatterns:    []string{"bla", "blubb"},
		LimitCPU:       10,
		LimitMemory:    100 * 1024 * 1024,
		LimitGPU: app.ConfigLimitGPU{
			Usage:   50,
			Encoder: 90,
			Decoder: 80,
			Memory:  24 * 1024 * 1024 * 1024,
		},
		LimitWaitFor: 20,
	}

	p := ProcessConfig{}
	p.Unmarshal(&original, nil)
	restored, _ := p.Marshal()

	require.Equal(t, &original, restored)
}

func TestProcessConfigZone(t *testing.T) {
	original := app.Config{
		ID:   "foobar",
		Zone: "",
	}

	// The default zone is shown as "$default" and stored as empty zone
	p := ProcessConfig{}
	p.Unmarshal(&original, nil)
	require.Equal(t, "$default", p.Zone)

	restored, _ := p.Marshal()
	require.Equal(t, "", restored.Zone)

	p.Zone = ""
	restored, _ = p.Marshal()
	require.Equal(t, "", restored.Zone)

	original.Zone = "foobar"
	p.Unmarshal(&original, nil)
	require.Equal(t, "foobar", p.Zone)

	restored, _ = p.Marshal()
	require.Equal(t, "foobar", restored.Zone)
}

func TestProcessConfigCleanupFilesystem(t *testing.T) {
	data := `{"id": "foobar", "input": [], "output": [{"id": "out", "address": "-", "cleanup": [
		{"filesystem": "mem", "pattern": "/a:b/*.ts", "max_files": 5},
		{"pattern": "disk:/c/*.ts", "max_file_age_seconds": 10}
	]}]}`

	p := ProcessConfig{}
	require.NoError(t, json.Unmarshal([]byte(data), &p))

	config, _ := p.Marshal()

	// The core gets the rules in the form [filesystem]:[pattern], a ":" in the pattern stays
	require.Equal(t, []app.ConfigIOCleanup{
		{Pattern: "mem:/a:b/*.ts", MaxFiles: 5},
		{Pattern: "disk:/c/*.ts", MaxFileAge: 10},
	}, config.Output[0].Cleanup)

	// The rules are returned in the form [filesystem]:[pattern], without the field filesystem
	p = ProcessConfig{}
	p.Unmarshal(config, nil)

	require.Equal(t, []ProcessConfigIOCleanup{
		{Pattern: "mem:/a:b/*.ts", MaxFiles: 5},
		{Pattern: "disk:/c/*.ts", MaxFileAge: 10},
	}, p.Output[0].Cleanup)

	out, err := json.Marshal(p.Output[0].Cleanup[0])
	require.NoError(t, err)
	require.NotContains(t, string(out), "filesystem")
}

func TestProcessConfigCleanupFilesystemInvalid(t *testing.T) {
	data := `{"id": "foobar", "input": [], "output": [{"id": "out", "address": "-", "cleanup": [
		{"filesystem": "mem:x", "pattern": "/*.ts"}
	]}]}`

	p := ProcessConfig{}
	err := json.Unmarshal([]byte(data), &p)
	require.ErrorContains(t, err, "the filesystem of a cleanup rule must not contain ':': mem:x")
}
