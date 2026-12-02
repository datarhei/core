package fs

import (
	"bytes"
	"testing"
	"time"

	"github.com/datarhei/core/v16/event"

	"github.com/stretchr/testify/require"
)

// nextMediaEvent returns the next media event from the channel, or nil if there's none within a second.
func nextMediaEvent(t *testing.T, ch <-chan event.Event) *event.MediaEvent {
	select {
	case e := <-ch:
		me, ok := e.(*event.MediaEvent)
		require.True(t, ok)
		return me
	case <-time.After(time.Second):
		return nil
	}
}

// requireMediaEvent checks that the next event has the given action and name. For a file that
// exists, the timestamp must be the time of its last modification.
func requireMediaEvent(t *testing.T, fs Filesystem, ch <-chan event.Event, action, name string) {
	e := nextMediaEvent(t, ch)
	require.NotNil(t, e, "missing event %s %s", action, name)
	require.Equal(t, action, e.Action)
	require.Equal(t, name, e.Name)

	if action == "remove" {
		require.WithinDuration(t, time.Now(), e.Timestamp, 5*time.Second)
		return
	}

	info, err := fs.Stat(name)
	require.NoError(t, err)
	require.Equal(t, info.ModTime(), e.Timestamp)
}

func testMediaEvents(t *testing.T, fs Filesystem) {
	ch, cancel, err := fs.Events()
	require.NoError(t, err)
	defer cancel()

	_, _, err = fs.WriteFile("/a/x.txt", []byte("x"))
	require.NoError(t, err)
	requireMediaEvent(t, fs, ch, "create", "/a/x.txt")

	// Make sure the modification time changes
	time.Sleep(10 * time.Millisecond)

	_, _, err = fs.WriteFile("/a/x.txt", []byte("xx"))
	require.NoError(t, err)
	requireMediaEvent(t, fs, ch, "update", "/a/x.txt")

	created, err := writeFileSafe(fs, "/a/y.txt", "y")
	require.NoError(t, err)
	require.True(t, created)
	requireMediaEvent(t, fs, ch, "create", "/a/y.txt")

	created, err = writeFileSafe(fs, "/a/y.txt", "yy")
	require.NoError(t, err)
	require.False(t, created)
	requireMediaEvent(t, fs, ch, "update", "/a/y.txt")

	_, err = fs.AppendFileReader("/a/x.txt", bytes.NewBufferString("x"), 1)
	require.NoError(t, err)
	requireMediaEvent(t, fs, ch, "update", "/a/x.txt")

	require.NoError(t, fs.Rename("/a/x.txt", "/b/x.txt"))
	requireMediaEvent(t, fs, ch, "create", "/b/x.txt")
	requireMediaEvent(t, fs, ch, "remove", "/a/x.txt")

	require.NoError(t, fs.Copy("/b/x.txt", "/b/z.txt"))
	requireMediaEvent(t, fs, ch, "create", "/b/z.txt")

	require.Equal(t, int64(3), fs.Remove("/b/z.txt"))
	requireMediaEvent(t, fs, ch, "remove", "/b/z.txt")

	files, _ := fs.RemoveList("/", ListOptions{Pattern: "/a/**"})
	require.Equal(t, []string{"/a/y.txt"}, files)
	requireMediaEvent(t, fs, ch, "remove", "/a/y.txt")

	// No further events, e.g. for temporary files
	require.Nil(t, nextMediaEvent(t, ch))
}

func writeFileSafe(fs Filesystem, path, data string) (bool, error) {
	_, created, err := fs.WriteFileSafe(path, []byte(data))
	return created, err
}

func testMediaFiles(t *testing.T, fs Filesystem) {
	_, _, err := fs.WriteFile("/a/x.txt", []byte("x"))
	require.NoError(t, err)

	time.Sleep(10 * time.Millisecond)

	_, _, err = fs.WriteFile("/b/y.txt", []byte("y"))
	require.NoError(t, err)

	files := map[string]time.Time{}
	for _, f := range fs.MediaFiles() {
		files[f.Name] = f.LastModified
	}

	require.Len(t, files, 2)

	for _, name := range []string{"/a/x.txt", "/b/y.txt"} {
		info, err := fs.Stat(name)
		require.NoError(t, err)
		require.Equal(t, info.ModTime(), files[name], name)
	}

	require.ElementsMatch(t, []string{"/a/x.txt", "/b/y.txt"}, fs.MediaList())
}

func newTestDiskFilesystem(t *testing.T) Filesystem {
	fs, err := NewRootedDiskFilesystem(RootedDiskConfig{
		Root: t.TempDir(),
	})
	require.NoError(t, err)

	return fs
}

func newTestMemFilesystem(t *testing.T) Filesystem {
	fs, err := NewMemFilesystem(MemConfig{})
	require.NoError(t, err)

	return fs
}

func TestDiskMediaEvents(t *testing.T) {
	testMediaEvents(t, newTestDiskFilesystem(t))
}

func TestMemMediaEvents(t *testing.T) {
	testMediaEvents(t, newTestMemFilesystem(t))
}

func TestDiskMediaFiles(t *testing.T) {
	testMediaFiles(t, newTestDiskFilesystem(t))
}

func TestMemMediaFiles(t *testing.T) {
	testMediaFiles(t, newTestMemFilesystem(t))
}

func testRenameCopyNames(t *testing.T, fs Filesystem) {
	_, _, err := fs.WriteFile("/a/x.txt", []byte("x"))
	require.NoError(t, err)

	require.NoError(t, fs.Rename("/a/x.txt", "/b/x.txt"))
	require.NoError(t, fs.Copy("/b/x.txt", "/c/x.txt"))

	names := []string{}
	for _, f := range fs.List("/", ListOptions{}) {
		names = append(names, f.Name())
	}

	// The files are listed with their new names
	require.ElementsMatch(t, []string{"/b/x.txt", "/c/x.txt"}, names)

	// The files can be removed by their new names
	files, _ := fs.RemoveList("/", ListOptions{Pattern: "/b/**"})
	require.Equal(t, []string{"/b/x.txt"}, files)

	files, _ = fs.RemoveList("/", ListOptions{Pattern: "/c/**"})
	require.Equal(t, []string{"/c/x.txt"}, files)

	require.Equal(t, int64(0), fs.Files())
}

func TestDiskRenameCopyNames(t *testing.T) {
	testRenameCopyNames(t, newTestDiskFilesystem(t))
}

func TestMemRenameCopyNames(t *testing.T) {
	testRenameCopyNames(t, newTestMemFilesystem(t))
}
