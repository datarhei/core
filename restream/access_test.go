package restream

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/restream/app"
	"github.com/datarhei/core/v16/restream/replace"

	"github.com/stretchr/testify/require"
)

// getAccessRestreamer returns a restreamer whose memfs placeholder contains the current value of password
func getAccessRestreamer(t *testing.T, password *atomic.Value) *restream {
	replacer := replace.New()

	replacer.RegisterReplaceFunc("memfs", func(params map[string]string, config *app.Config, section string) string {
		return "http://" + config.Owner + ":" + password.Load().(string) + "@localhost/memfs"
	}, nil)

	rs, err := getDummyRestreamer(nil, nil, nil, replacer, false)
	require.NoError(t, err)

	return rs.(*restream)
}

// requireCommandContains waits until the command of the running process contains s
func requireCommandContains(t *testing.T, rs *restream, id string, s string) {
	t.Helper()

	require.Eventually(t, func() bool {
		state, err := rs.GetProcessState(app.ProcessID{ID: id})
		if err != nil || state.State != "running" {
			return false
		}

		return strings.Contains(strings.Join(state.Command, " "), s)
	}, 10*time.Second, 50*time.Millisecond, "the command of '%s' doesn't contain '%s'", id, s)
}

func TestRestartResolvesAccessPlaceholders(t *testing.T) {
	t.Parallel()

	password := &atomic.Value{}
	password.Store("pw1")

	rs := getAccessRestreamer(t, password)

	process := getDummyProcess()
	process.Owner = "bob"
	process.Output[0].Options = append(process.Output[0].Options, "-metadata", "url={memfs}/out.txt")

	require.NoError(t, rs.AddProcess(process))

	task, ok := rs.tasks.LoadUnsafe(app.ProcessID{ID: process.ID})
	require.True(t, ok)
	require.Equal(t, "url={memfs}/out.txt", task.config.Output[0].Options[len(task.config.Output[0].Options)-1])

	require.NoError(t, rs.StartProcess(app.ProcessID{ID: process.ID}))
	requireCommandContains(t, rs, process.ID, "url=http://bob:pw1@localhost/memfs/out.txt")

	// A restart uses the new credentials
	password.Store("pw2")

	require.NoError(t, rs.RestartProcess(app.ProcessID{ID: process.ID}))
	requireCommandContains(t, rs, process.ID, "url=http://bob:pw2@localhost/memfs/out.txt")

	require.NoError(t, rs.StopProcess(app.ProcessID{ID: process.ID}))
}

func TestRestartResolvesReferences(t *testing.T) {
	t.Parallel()

	password := &atomic.Value{}
	password.Store("pw1")

	rs := getAccessRestreamer(t, password)

	processA := getDummyProcess()
	processA.ID = "a"
	processA.Owner = "alice"
	processA.Output[0].Address = "{memfs}/a.txt"

	require.NoError(t, rs.AddProcess(processA))

	// Unknown references are rejected when the process is added
	processB := getDummyProcess()
	processB.ID = "b"
	processB.Owner = "bob"
	processB.Input[0].Address = "#x:output=out"

	require.Error(t, rs.AddProcess(processB))

	processB.Input[0].Address = "#a:output=out"

	require.NoError(t, rs.AddProcess(processB))

	task, ok := rs.tasks.LoadUnsafe(app.ProcessID{ID: "b"})
	require.True(t, ok)
	require.Equal(t, "#a:output=out", task.config.Input[0].Address)

	// The reference has the credentials of the owner of the referenced process
	require.NoError(t, rs.StartProcess(app.ProcessID{ID: "b"}))
	requireCommandContains(t, rs, "b", "http://alice:pw1@localhost/memfs/a.txt")

	// A restart uses the new credentials
	password.Store("pw2")

	require.NoError(t, rs.RestartProcess(app.ProcessID{ID: "b"}))
	requireCommandContains(t, rs, "b", "http://alice:pw2@localhost/memfs/a.txt")

	require.NoError(t, rs.StopProcess(app.ProcessID{ID: "b"}))
}

// progressEventIDs returns the IDs that the task assigns to an input and an output with the given
// addresses in a progress event
func progressEventIDs(task *task, input, output string) (string, string) {
	e := task.RewriteEvent(&event.ProcessEvent{
		Type: "progress",
		Progress: &event.ProcessProgress{
			Input:  []event.ProcessProgressInput{{URL: input}},
			Output: []event.ProcessProgressOutput{{URL: output}},
		},
	}).(*event.ProcessEvent)

	return e.Progress.Input[0].ID, e.Progress.Output[0].ID
}

func TestStartConfigMapsIDs(t *testing.T) {
	t.Parallel()

	password := &atomic.Value{}
	password.Store("pw1")

	rs := getAccessRestreamer(t, password)

	process := getDummyProcess()
	process.Owner = "bob"
	process.Output[0].Address = "{memfs}/out.m3u8"

	require.NoError(t, rs.AddProcess(process))

	task, ok := rs.tasks.LoadUnsafe(app.ProcessID{ID: process.ID})
	require.True(t, ok)

	input := process.Input[0].Address
	output := "http://bob:pw1@localhost/memfs/out.m3u8"

	// Before the first start, only addresses without placeholders are known
	inputID, outputID := progressEventIDs(task, input, output)
	require.Equal(t, process.Input[0].ID, inputID)
	require.Equal(t, "", outputID)

	require.NoError(t, rs.StartProcess(app.ProcessID{ID: process.ID}))
	requireCommandContains(t, rs, process.ID, output)

	// The config of the start has the placeholders resolved, as ffmpeg reports the addresses
	config := task.startConfig.Load()
	require.NotNil(t, config)
	require.Equal(t, output, config.Output[0].Address)
	require.Equal(t, "{memfs}/out.m3u8", task.config.Output[0].Address)

	inputID, outputID = progressEventIDs(task, input, output)
	require.Equal(t, process.Input[0].ID, inputID)
	require.Equal(t, process.Output[0].ID, outputID)

	// A restart with new credentials maps the new addresses
	password.Store("pw2")

	require.NoError(t, rs.RestartProcess(app.ProcessID{ID: process.ID}))
	requireCommandContains(t, rs, process.ID, "http://bob:pw2@localhost/memfs/out.m3u8")

	_, outputID = progressEventIDs(task, input, "http://bob:pw2@localhost/memfs/out.m3u8")
	require.Equal(t, process.Output[0].ID, outputID)

	require.NoError(t, rs.StopProcess(app.ProcessID{ID: process.ID}))
}
