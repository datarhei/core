package fs

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// failingReader returns some data and then fails, like an interrupted upload.
type failingReader struct {
	r io.Reader
}

func (f *failingReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err == io.EOF {
		return n, errors.New("connection reset")
	}

	return n, err
}

func TestDiskWriteFileReaderInterrupted(t *testing.T) {
	root := t.TempDir()

	fs, err := NewRootedDiskFilesystem(RootedDiskConfig{
		Root: root,
	})
	require.NoError(t, err)

	size, created, err := fs.WriteFileReader("/player/video.min.js", strings.NewReader("complete file content"))
	require.NoError(t, err)
	require.Equal(t, int64(21), size)
	require.True(t, created)

	_, _, err = fs.WriteFileReader("/player/video.min.js", &failingReader{r: strings.NewReader("partial")})
	require.Error(t, err)

	data, err := fs.ReadFile("/player/video.min.js")
	require.NoError(t, err)
	require.Equal(t, "complete file content", string(data), "an interrupted write must not truncate the existing file")

	entries, err := os.ReadDir(root + "/player")
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary files must be left behind")

	size, created, err = fs.WriteFileReader("/player/video.min.js", strings.NewReader("new content"))
	require.NoError(t, err)
	require.Equal(t, int64(11), size)
	require.False(t, created)

	data, err = fs.ReadFile("/player/video.min.js")
	require.NoError(t, err)
	require.Equal(t, "new content", string(data))
}

func TestDiskWriteFileReaderKeepsMode(t *testing.T) {
	root := t.TempDir()

	fs, err := NewRootedDiskFilesystem(RootedDiskConfig{
		Root: root,
	})
	require.NoError(t, err)

	_, _, err = fs.WriteFileReader("/foo", strings.NewReader("xxx"))
	require.NoError(t, err)

	info, err := os.Stat(root + "/foo")
	require.NoError(t, err)
	mode := info.Mode().Perm()

	_, _, err = fs.WriteFileReader("/foo", strings.NewReader("yyyy"))
	require.NoError(t, err)

	info, err = os.Stat(root + "/foo")
	require.NoError(t, err)
	require.Equal(t, mode, info.Mode().Perm())
	require.Equal(t, int64(4), info.Size())
}
