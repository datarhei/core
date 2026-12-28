package fs

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func newMemFS() Filesystem {
	mem, _ := NewMemFilesystem(MemConfig{})

	return mem
}

func TestNewSized(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, false)

	cur, max := fs.Size()

	require.Equal(t, int64(0), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(0), cur)
}

func TestSizedResize(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, false)

	cur, max := fs.Size()

	require.Equal(t, int64(0), cur)
	require.Equal(t, int64(10), max)

	err := fs.Resize(20)
	require.NoError(t, err)

	cur, max = fs.Size()

	require.Equal(t, int64(0), cur)
	require.Equal(t, int64(20), max)
}

func TestSizedResizePurge(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, false)

	cur, max := fs.Size()

	require.Equal(t, int64(0), cur)
	require.Equal(t, int64(10), max)

	fs.WriteFileReader("/foobar", strings.NewReader("xxxxxxxxxx"), -1)

	cur, max = fs.Size()

	require.Equal(t, int64(10), cur)
	require.Equal(t, int64(10), max)

	err := fs.Resize(5)
	require.NoError(t, err)

	cur, max = fs.Size()

	require.Equal(t, int64(0), cur)
	require.Equal(t, int64(5), max)
}

func TestSizedWrite(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, false)

	cur, max := fs.Size()

	require.Equal(t, int64(0), cur)
	require.Equal(t, int64(10), max)

	size, created, err := fs.WriteFileReader("/foobar", strings.NewReader("xxxxx"), -1)
	require.NoError(t, err)
	require.Equal(t, int64(5), size)
	require.Equal(t, true, created)

	cur, max = fs.Size()

	require.Equal(t, int64(5), cur)
	require.Equal(t, int64(10), max)

	_, _, err = fs.WriteFile("/foobaz", []byte("xxxxxx"))
	require.Error(t, err)

	_, _, err = fs.WriteFileReader("/foobaz", strings.NewReader("xxxxxx"), -1)
	require.Error(t, err)

	_, _, err = fs.WriteFileSafe("/foobaz", []byte("xxxxxx"))
	require.Error(t, err)
}

func TestSizedReplaceNoPurge(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, false)

	data := strings.NewReader("xxxxx")

	size, created, err := fs.WriteFileReader("/foobar", data, -1)

	require.Nil(t, err)
	require.Equal(t, int64(5), size)
	require.Equal(t, true, created)

	cur, max := fs.Size()

	require.Equal(t, int64(5), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(1), cur)

	data = strings.NewReader("yyy")

	size, created, err = fs.WriteFileReader("/foobar", data, -1)

	require.Nil(t, err)
	require.Equal(t, int64(3), size)
	require.Equal(t, false, created)

	cur, max = fs.Size()

	require.Equal(t, int64(3), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(1), cur)
}

func TestSizedReplacePurge(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, true)

	data1 := strings.NewReader("xxx")
	data2 := strings.NewReader("yyy")
	data3 := strings.NewReader("zzz")

	fs.WriteFileReader("/foobar1", data1, -1)
	fs.WriteFileReader("/foobar2", data2, -1)
	fs.WriteFileReader("/foobar3", data3, -1)

	cur, max := fs.Size()

	require.Equal(t, int64(9), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(3), cur)

	data4 := strings.NewReader("zzzzz")

	size, _, _ := fs.WriteFileReader("/foobar1", data4, -1)

	require.Equal(t, int64(5), size)

	cur, max = fs.Size()

	require.Equal(t, int64(8), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(2), cur)
}

func TestSizedReplaceUnlimited(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), -1, false)

	data := strings.NewReader("xxxxx")

	size, created, err := fs.WriteFileReader("/foobar", data, -1)

	require.Nil(t, err)
	require.Equal(t, int64(5), size)
	require.Equal(t, true, created)

	cur, max := fs.Size()

	require.Equal(t, int64(5), cur)
	require.Equal(t, int64(-1), max)

	cur = fs.Files()

	require.Equal(t, int64(1), cur)

	data = strings.NewReader("yyy")

	size, created, err = fs.WriteFileReader("/foobar", data, -1)

	require.Nil(t, err)
	require.Equal(t, int64(3), size)
	require.Equal(t, false, created)

	cur, max = fs.Size()

	require.Equal(t, int64(3), cur)
	require.Equal(t, int64(-1), max)

	cur = fs.Files()

	require.Equal(t, int64(1), cur)
}

func TestSizedTooBigNoPurge(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, false)

	data := strings.NewReader("xxxxxyyyyyz")

	size, _, err := fs.WriteFileReader("/foobar", data, -1)
	require.Error(t, err)
	require.Equal(t, int64(-1), size)
}

func TestSizedTooBigPurge(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, true)

	data1 := strings.NewReader("xxxxx")
	data2 := strings.NewReader("yyyyy")

	fs.WriteFileReader("/foobar1", data1, -1)
	fs.WriteFileReader("/foobar2", data2, -1)

	data := strings.NewReader("xxxxxyyyyyz")

	size, _, err := fs.WriteFileReader("/foobar", data, -1)
	require.Error(t, err)
	require.Equal(t, int64(-1), size)

	require.Equal(t, int64(2), fs.Files())
}

func TestSizedFullSpaceNoPurge(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, false)

	data1 := strings.NewReader("xxxxx")
	data2 := strings.NewReader("yyyyy")

	fs.WriteFileReader("/foobar1", data1, -1)
	fs.WriteFileReader("/foobar2", data2, -1)

	cur, max := fs.Size()

	require.Equal(t, int64(10), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(2), cur)

	data3 := strings.NewReader("zzzzz")

	size, _, err := fs.WriteFileReader("/foobar3", data3, -1)
	require.Error(t, err)
	require.Equal(t, int64(-1), size)
}

func TestSizedFullSpacePurge(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, true)

	data1 := strings.NewReader("xxxxx")
	data2 := strings.NewReader("yyyyy")

	fs.WriteFileReader("/foobar1", data1, -1)
	fs.WriteFileReader("/foobar2", data2, -1)

	cur, max := fs.Size()

	require.Equal(t, int64(10), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(2), cur)

	data3 := strings.NewReader("zzzzz")

	size, _, _ := fs.WriteFileReader("/foobar3", data3, -1)

	require.Equal(t, int64(5), size)

	cur, max = fs.Size()

	require.Equal(t, int64(10), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(2), cur)
}

func TestSizedFullSpacePurgeMulti(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10, true)

	data1 := strings.NewReader("xxx")
	data2 := strings.NewReader("yyy")
	data3 := strings.NewReader("zzz")

	fs.WriteFileReader("/foobar1", data1, -1)
	fs.WriteFileReader("/foobar2", data2, -1)
	fs.WriteFileReader("/foobar3", data3, -1)

	cur, max := fs.Size()

	require.Equal(t, int64(9), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(3), cur)

	data4 := strings.NewReader("zzzzz")

	size, _, _ := fs.WriteFileReader("/foobar4", data4, -1)

	require.Equal(t, int64(5), size)

	cur, max = fs.Size()

	require.Equal(t, int64(8), cur)
	require.Equal(t, int64(10), max)

	cur = fs.Files()

	require.Equal(t, int64(2), cur)
}

func TestSizedPurgeOrder(t *testing.T) {
	// The memory filesystem is created outside of the bubble, because the goroutine for its
	// events doesn't end.
	memfs := newMemFS()

	synctest.Test(t, func(t *testing.T) {
		fs, _ := NewSizedFilesystem(memfs, 10, true)

		data1 := strings.NewReader("xxxxx")
		data2 := strings.NewReader("yyyyy")
		data3 := strings.NewReader("zzzzz")

		fs.WriteFileReader("/foobar1", data1, -1)
		time.Sleep(1 * time.Second)
		fs.WriteFileReader("/foobar2", data2, -1)
		time.Sleep(1 * time.Second)
		fs.WriteFileReader("/foobar3", data3, -1)

		file := fs.Open("/foobar1")

		require.Nil(t, file)
	})
}

func TestSizedWriteHint(t *testing.T) {
	data := []byte("0123456789")

	for _, purge := range []bool{false, true} {
		t.Run(fmt.Sprintf("purge=%v", purge), func(t *testing.T) {
			fs, _ := NewSizedFilesystem(newMemFS(), 20, purge)

			// Correct hint
			size, created, err := fs.WriteFileReader("/exact", iotest.HalfReader(bytes.NewReader(data)), len(data))
			require.NoError(t, err)
			require.True(t, created)
			require.Equal(t, int64(10), size)

			// Hint larger than the data: the real size counts
			size, _, err = fs.WriteFileReader("/large", iotest.HalfReader(bytes.NewReader(data[:4])), len(data))
			require.NoError(t, err)
			require.Equal(t, int64(4), size)

			cur, _ := fs.Size()
			require.Equal(t, int64(14), cur)

			// More data than announced is rejected and nothing is stored
			_, _, err = fs.WriteFileReader("/small", iotest.HalfReader(bytes.NewReader(data[:6])), 3)
			require.Error(t, err)
			require.False(t, sizedHas(fs, "/small"))

			_, err = fs.AppendFileReader("/large", iotest.HalfReader(bytes.NewReader(data[:6])), 3)
			require.Error(t, err)

			stored, err := fs.ReadFile("/large")
			require.NoError(t, err)
			require.Equal(t, data[:4], stored)

			cur, _ = fs.Size()
			require.Equal(t, int64(14), cur)

			// Append with a correct hint
			size, err = fs.AppendFileReader("/large", bytes.NewReader(data[4:6]), 2)
			require.NoError(t, err)
			require.Equal(t, int64(2), size)

			stored, err = fs.ReadFile("/large")
			require.NoError(t, err)
			require.Equal(t, data[:6], stored)

			cur, _ = fs.Size()
			require.Equal(t, int64(16), cur)
		})
	}
}

func TestSizedWriteNoHint(t *testing.T) {
	data := []byte("0123456789")

	fs, _ := NewSizedFilesystem(newMemFS(), 15, false)

	size, _, err := fs.WriteFileReader("/a", iotest.HalfReader(bytes.NewReader(data)), -1)
	require.NoError(t, err)
	require.Equal(t, int64(10), size)

	length, capacity := storedFile(t, fs.(*sizedFilesystem).Filesystem, "/a")
	require.Equal(t, 10, length)
	require.Equal(t, 10, capacity)

	// Doesn't fit anymore
	_, _, err = fs.WriteFileReader("/b", iotest.HalfReader(bytes.NewReader(data)), -1)
	require.Error(t, err)
	require.False(t, sizedHas(fs, "/b"))

	// Too big at all
	_, _, err = fs.WriteFileReader("/c", bytes.NewReader(bytes.Repeat(data, 2)), -1)
	require.Error(t, err)
	require.False(t, sizedHas(fs, "/c"))

	size, err = fs.AppendFileReader("/a", iotest.HalfReader(bytes.NewReader(data[:5])), -1)
	require.NoError(t, err)
	require.Equal(t, int64(5), size)

	length, capacity = storedFile(t, fs.(*sizedFilesystem).Filesystem, "/a")
	require.Equal(t, 15, length)
	require.Equal(t, 15, capacity)

	_, err = fs.AppendFileReader("/a", iotest.HalfReader(bytes.NewReader(data[:1])), -1)
	require.Error(t, err)

	cur, _ := fs.Size()
	require.Equal(t, int64(15), cur)
}

func TestSizedWriteHintExactSize(t *testing.T) {
	fs, _ := NewSizedFilesystem(newMemFS(), 10*1024*1024, false)

	data := bytes.Repeat([]byte{'x'}, 1024*1024)

	_, _, err := fs.WriteFileReader("/a", iotest.HalfReader(bytes.NewReader(data)), len(data))
	require.NoError(t, err)

	length, capacity := storedFile(t, fs.(*sizedFilesystem).Filesystem, "/a")
	require.Equal(t, len(data), length)
	require.Equal(t, len(data), capacity)
}

func sizedHas(fs Filesystem, path string) bool {
	_, err := fs.Stat(path)
	return err == nil
}
