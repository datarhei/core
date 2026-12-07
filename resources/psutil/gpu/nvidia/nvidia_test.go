package nvidia

import (
	"bytes"
	"os"
	"sync"
	"testing"

	"github.com/datarhei/core/v16/internal/testhelper"
	"github.com/datarhei/core/v16/resources/psutil/gpu"
	"github.com/stretchr/testify/require"
)

func TestParseQuery(t *testing.T) {
	data, err := os.ReadFile("./fixtures/query1.xml")
	require.NoError(t, err)

	nv, err := parseQuery(data)
	require.NoError(t, err)

	require.Equal(t, Stats{
		GPU: []GPUStats{
			{
				ID:           "00000000:01:00.0",
				Name:         "NVIDIA GeForce GTX 1080",
				Architecture: "Pascal",
				MemoryTotal:  8119 * 1024 * 1024,
				MemoryUsed:   918 * 1024 * 1024,
				Usage:        15,
				UsageEncoder: 3,
				UsageDecoder: 0,
			},
		},
	}, nv)

	data, err = os.ReadFile("./fixtures/query2.xml")
	require.NoError(t, err)

	nv, err = parseQuery(data)
	require.NoError(t, err)

	require.Equal(t, Stats{
		GPU: []GPUStats{
			{
				ID:           "00000000:01:00.0",
				Name:         "NVIDIA L4",
				Architecture: "Ada Lovelace",
				MemoryTotal:  23034 * 1024 * 1024,
				MemoryUsed:   1 * 1024 * 1024,
				Usage:        2,
				UsageEncoder: 0,
				UsageDecoder: 0,
			},
			{
				ID:           "00000000:C1:00.0",
				Name:         "NVIDIA L4",
				Architecture: "Ada Lovelace",
				MemoryTotal:  23034 * 1024 * 1024,
				MemoryUsed:   1 * 1024 * 1024,
				Usage:        3,
				UsageEncoder: 0,
				UsageDecoder: 0,
			},
		},
	}, nv)

	data, err = os.ReadFile("./fixtures/query3.xml")
	require.NoError(t, err)

	nv, err = parseQuery(data)
	require.NoError(t, err)

	require.Equal(t, Stats{
		GPU: []GPUStats{
			{
				ID:           "00000000:01:00.0",
				Name:         "GeForce GTX 1080",
				MemoryTotal:  8119 * 1024 * 1024,
				MemoryUsed:   2006 * 1024 * 1024,
				Usage:        32,
				UsageEncoder: 17,
				UsageDecoder: 25,
			},
		},
	}, nv)
}

func TestProcessMatcher(t *testing.T) {
	matcher := newProcessMatcher()

	_, err := matcher.Parse([]byte("# gpu        pid  type    sm   mem   enc   dec    fb   command"))
	require.Error(t, err)

	require.Equal(t, map[string]int{
		"gpu":     0,
		"pid":     1,
		"type":    2,
		"sm":      3,
		"mem":     4,
		"enc":     5,
		"dec":     6,
		"fb":      7,
		"command": 8,
	}, matcher.mapping)

	p, err := matcher.Parse([]byte("    0       7372     C     42     1     12     34   136   ffmpeg "))
	require.NoError(t, err)

	require.Equal(t, Process{
		Index:   0,
		PID:     7372,
		Memory:  136 * 1024 * 1024,
		Usage:   42,
		Encoder: 12,
		Decoder: 34,
	}, p)
}

func TestParseProcess(t *testing.T) {
	data, err := os.ReadFile("./fixtures/process_1.txt")
	require.NoError(t, err)

	matcher := newProcessMatcher()
	lines := bytes.Split(data, []byte("\n"))
	process := map[int32]Process{}

	for _, line := range lines {
		p, err := matcher.Parse(line)
		if err != nil {
			continue
		}

		process[p.PID] = p
	}

	require.Equal(t, map[int32]Process{
		7372: {
			Index:   0,
			PID:     7372,
			Memory:  136 * 1024 * 1024,
			Usage:   2,
			Encoder: 2,
			Decoder: 0,
		},
		12176: {
			Index:   0,
			PID:     12176,
			Memory:  782 * 1024 * 1024,
			Usage:   7,
			Encoder: 2,
			Decoder: 6,
		},
		20035: {
			Index:   0,
			PID:     20035,
			Memory:  1145 * 1024 * 1024,
			Usage:   7,
			Encoder: 4,
			Decoder: 3,
		},
		20141: {
			Index:   0,
			PID:     20141,
			Memory:  429 * 1024 * 1024,
			Usage:   5,
			Encoder: 1,
			Decoder: 3,
		},
		29591: {
			Index:   0,
			PID:     29591,
			Memory:  435 * 1024 * 1024,
			Usage:   0,
			Encoder: 1,
			Decoder: 1,
		},
	}, process)

	data, err = os.ReadFile("./fixtures/process_2.txt")
	require.NoError(t, err)

	lines = bytes.Split(data, []byte("\n"))
	process = map[int32]Process{}

	for _, line := range lines {
		p, err := matcher.Parse(line)
		if err != nil {
			continue
		}

		process[p.PID] = p
	}

	require.Equal(t, map[int32]Process{
		3908637: {
			Index:   0,
			PID:     3908637,
			Memory:  1209 * 1024 * 1024,
			Usage:   5,
			Encoder: 3,
			Decoder: 0,
		},
	}, process)
}

func TestParseProcessNoProcesses(t *testing.T) {
	data, err := os.ReadFile("./fixtures/process_noprocesses.txt")
	require.NoError(t, err)

	matcher := newProcessMatcher()
	lines := bytes.Split(data, []byte("\n"))
	process := map[int32]Process{}

	for _, line := range lines {
		p, err := matcher.Parse(line)
		if err != nil {
			continue
		}

		process[p.PID] = p
	}

	require.Equal(t, map[int32]Process{}, process)
}

func TestWriterQuery(t *testing.T) {
	data, err := os.ReadFile("./fixtures/query2.xml")
	require.NoError(t, err)

	wr := &writerQuery{
		ch:         make(chan Stats, 1),
		terminator: []byte("</nvidia_smi_log>"),
	}

	stats := Stats{}
	wg := sync.WaitGroup{}
	wg.Add(1)

	go func() {
		defer wg.Done()

		for s := range wr.ch {
			stats = s
		}
	}()

	_, err = wr.Write(data)
	require.NoError(t, err)

	close(wr.ch)

	wg.Wait()

	require.Equal(t, Stats{
		GPU: []GPUStats{
			{
				ID:           "00000000:01:00.0",
				Name:         "NVIDIA L4",
				Architecture: "Ada Lovelace",
				MemoryTotal:  23034 * 1024 * 1024,
				MemoryUsed:   1 * 1024 * 1024,
				Usage:        2,
				UsageEncoder: 0,
				UsageDecoder: 0,
			},
			{
				ID:           "00000000:C1:00.0",
				Name:         "NVIDIA L4",
				Architecture: "Ada Lovelace",
				MemoryTotal:  23034 * 1024 * 1024,
				MemoryUsed:   1 * 1024 * 1024,
				Usage:        3,
				UsageEncoder: 0,
				UsageDecoder: 0,
			},
		},
	}, stats)
}

func TestWriterProcess(t *testing.T) {
	data, err := os.ReadFile("./fixtures/process_1.txt")
	require.NoError(t, err)

	wr := &writerProcess{
		ch:         make(chan Process, 32),
		terminator: []byte("\n"),
		matcher:    newProcessMatcher(),
	}

	process := map[int32]Process{}
	wg := sync.WaitGroup{}
	wg.Add(1)

	go func() {
		defer wg.Done()
		for p := range wr.ch {
			process[p.PID] = p
		}
	}()

	_, err = wr.Write(data)
	require.NoError(t, err)

	close(wr.ch)

	wg.Wait()

	require.Equal(t, map[int32]Process{
		7372: {
			Index:   0,
			PID:     7372,
			Memory:  136 * 1024 * 1024,
			Usage:   2,
			Encoder: 2,
			Decoder: 0,
		},
		12176: {
			Index:   0,
			PID:     12176,
			Memory:  782 * 1024 * 1024,
			Usage:   7,
			Encoder: 2,
			Decoder: 6,
		},
		20035: {
			Index:   0,
			PID:     20035,
			Memory:  1145 * 1024 * 1024,
			Usage:   7,
			Encoder: 4,
			Decoder: 3,
		},
		20141: {
			Index:   0,
			PID:     20141,
			Memory:  429 * 1024 * 1024,
			Usage:   5,
			Encoder: 1,
			Decoder: 3,
		},
		29591: {
			Index:   0,
			PID:     29591,
			Memory:  435 * 1024 * 1024,
			Usage:   0,
			Encoder: 1,
			Decoder: 1,
		},
	}, process)

	data, err = os.ReadFile("./fixtures/process_2.txt")
	require.NoError(t, err)

	wr = &writerProcess{
		ch:         make(chan Process, 32),
		terminator: []byte("\n"),
		matcher:    newProcessMatcher(),
	}

	process = map[int32]Process{}
	wg = sync.WaitGroup{}
	wg.Add(1)

	go func() {
		defer wg.Done()
		for p := range wr.ch {
			process[p.PID] = p
		}
	}()

	_, err = wr.Write(data)
	require.NoError(t, err)

	close(wr.ch)

	wg.Wait()

	require.Equal(t, map[int32]Process{
		3908637: {
			Index:   0,
			PID:     3908637,
			Memory:  1209 * 1024 * 1024,
			Usage:   5,
			Encoder: 3,
			Decoder: 0,
		},
	}, process)
}

func TestNvidiaGPUCount(t *testing.T) {
	binary, err := testhelper.BuildBinary("nvidia-smi")
	require.NoError(t, err, "Failed to build helper program")

	nv := New(binary)

	t.Cleanup(func() {
		nv.Close()
	})

	_, ok := nv.(*dummy)
	require.False(t, ok)

	count, err := nv.Count()
	require.NoError(t, err)
	require.NotEqual(t, 0, count)
}

func TestNvidiaGPUStats(t *testing.T) {
	binary, err := testhelper.BuildBinary("nvidia-smi")
	require.NoError(t, err, "Failed to build helper program")

	nv := New(binary)

	t.Cleanup(func() {
		nv.Close()
	})

	_, ok := nv.(*dummy)
	require.False(t, ok)

	stats, err := nv.Stats()
	require.NoError(t, err)
	require.Equal(t, []gpu.Stats{
		{
			Index:        0,
			ID:           "00000000:01:00.0",
			Name:         "NVIDIA L4",
			Architecture: "Ada Lovelace",
			MemoryTotal:  23034 * 1024 * 1024,
			MemoryUsed:   1 * 1024 * 1024,
			Usage:        2,
			Encoder:      0,
			Decoder:      0,
			Process: []gpu.Process{
				{
					Index:   0,
					PID:     7372,
					Memory:  136 * 1024 * 1024,
					Usage:   2,
					Encoder: 2,
					Decoder: 0,
				},
				{
					Index:   0,
					PID:     12176,
					Memory:  782 * 1024 * 1024,
					Usage:   5,
					Encoder: 3,
					Decoder: 7,
				},
				{
					Index:   0,
					PID:     29591,
					Memory:  435 * 1024 * 1024,
					Usage:   2,
					Encoder: 0,
					Decoder: 2,
				},
			},
		},
		{
			Index:        1,
			ID:           "00000000:C1:00.0",
			Name:         "NVIDIA L4",
			Architecture: "Ada Lovelace",
			MemoryTotal:  23034 * 1024 * 1024,
			MemoryUsed:   1 * 1024 * 1024,
			Usage:        3,
			Encoder:      0,
			Decoder:      0,
			Process: []gpu.Process{
				{
					Index:   1,
					PID:     20035,
					Memory:  1145 * 1024 * 1024,
					Usage:   8,
					Encoder: 4,
					Decoder: 1,
				},
				{
					Index:   1,
					PID:     20141,
					Memory:  429 * 1024 * 1024,
					Usage:   2,
					Encoder: 1,
					Decoder: 3,
				},
			},
		},
	}, stats)
}

func TestNvidiaGPUProcess(t *testing.T) {
	binary, err := testhelper.BuildBinary("nvidia-smi")
	require.NoError(t, err, "Failed to build helper program")

	nv := New(binary)

	t.Cleanup(func() {
		nv.Close()
	})

	_, ok := nv.(*dummy)
	require.False(t, ok)

	proc, err := nv.Process(12176)
	require.NoError(t, err)
	require.Equal(t, gpu.Process{
		Index:   0,
		PID:     12176,
		Memory:  782 * 1024 * 1024,
		Usage:   5,
		Encoder: 3,
		Decoder: 7,
	}, proc)
}

func TestProcessMatcherIncompleteLines(t *testing.T) {
	header := "# gpu        pid  type    sm   mem   enc   dec    fb   command"

	// A data line before the header can't be parsed
	matcher := newProcessMatcher()

	_, err := matcher.Parse([]byte("    0       7372     C     42     1     12     34   136   ffmpeg"))
	require.Error(t, err)

	_, err = matcher.Parse([]byte(header))
	require.Error(t, err)

	for _, line := range []string{
		"",
		"\n",
		"   ",
		"\t \n",
		"    0",
		"    0       1234     C",
		"    0       1234     C     42     1     12     34",
	} {
		require.NotPanics(t, func() {
			_, err := matcher.Parse([]byte(line))
			require.Error(t, err, "%q", line)
		}, "%q", line)
	}

	// After incomplete lines, complete lines are parsed again
	p, err := matcher.Parse([]byte("    0       7372     C     42     1     12     34   136   ffmpeg\n"))
	require.NoError(t, err)
	require.Equal(t, Process{Index: 0, PID: 7372, Memory: 136 * 1024 * 1024, Usage: 42, Encoder: 12, Decoder: 34}, p)

	// The name of the command is not needed, and more columns don't matter
	p, err = matcher.Parse([]byte("    1       7373     C     5     1     -     -   10"))
	require.NoError(t, err)
	require.Equal(t, Process{Index: 1, PID: 7373, Memory: 10 * 1024 * 1024, Usage: 5}, p)

	p, err = matcher.Parse([]byte("    1       7374     C     5     1     2     3   10   ffmpeg -i input"))
	require.NoError(t, err)
	require.Equal(t, Process{Index: 1, PID: 7374, Memory: 10 * 1024 * 1024, Usage: 5, Encoder: 2, Decoder: 3}, p)
}

func TestWriterProcessIncompleteLines(t *testing.T) {
	wr := &writerProcess{
		ch:         make(chan Process, 32),
		terminator: []byte("\n"),
		matcher:    newProcessMatcher(),
	}

	data := "# gpu        pid  type    sm   mem   enc   dec    fb   command\n" +
		"# Idx          #   C/G     %     %     %     %    MB   name\n" +
		"    0       7372     C     2     0     2     -   136   ffmpeg\n" +
		"\n" +
		"    0       1234     C\n" +
		"   \n" +
		"    0      12176     C     5     2     3     7   782   ffmpeg\n\n"

	require.NotPanics(t, func() {
		n, err := wr.Write([]byte(data))
		require.NoError(t, err)
		require.Equal(t, len(data), n)
	})

	close(wr.ch)

	pids := []int32{}
	for p := range wr.ch {
		pids = append(pids, p.PID)
	}

	require.Equal(t, []int32{7372, 12176}, pids)
}
