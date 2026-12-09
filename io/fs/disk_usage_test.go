package fs

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newUsageDiskFilesystem(t *testing.T) (*diskFilesystem, string) {
	root := t.TempDir()

	fs, err := NewRootedDiskFilesystem(RootedDiskConfig{Root: root})
	require.NoError(t, err)

	return fs.(*diskFilesystem), root
}

// expire makes the next usage walk the filesystem, as if the interval had passed
func (fs *diskFilesystem) expire() {
	fs.usageLock.Lock()
	defer fs.usageLock.Unlock()

	fs.lastSizeCheck = time.Now().Add(-diskUsageInterval)
}

func requireUsage(t *testing.T, fs *diskFilesystem, size, files int64) {
	t.Helper()

	cur, limit := fs.Size()
	require.Equal(t, size, cur, "size")
	require.Equal(t, int64(-1), limit, "limit")
	require.Equal(t, files, fs.Files(), "files")
}

func TestDiskUsageCached(t *testing.T) {
	fs, root := newUsageDiskFilesystem(t)

	requireUsage(t, fs, 0, 0)

	// Written directly, not through the filesystem, like ffmpeg does
	require.NoError(t, os.WriteFile(filepath.Join(root, "direct"), []byte("12345"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "dir"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "dir", "direct"), []byte("123"), 0644))

	// No walk within the interval
	requireUsage(t, fs, 0, 0)

	fs.expire()

	requireUsage(t, fs, 8, 2)
}

func TestDiskUsageAdjusted(t *testing.T) {
	fs, root := newUsageDiskFilesystem(t)

	requireUsage(t, fs, 0, 0)

	// A file written directly, which only shows up with a walk. As long as it doesn't
	// show up, no walk happened.
	require.NoError(t, os.WriteFile(filepath.Join(root, "direct"), []byte("1000000000"), 0644))

	_, _, err := fs.WriteFile("/a", []byte("12345"))
	require.NoError(t, err)
	requireUsage(t, fs, 5, 1)

	// Replace with a smaller file
	_, _, err = fs.WriteFileReader("/a", strings.NewReader("12"), -1)
	require.NoError(t, err)
	requireUsage(t, fs, 2, 1)

	_, _, err = fs.WriteFileSafe("/b", []byte("1234"))
	require.NoError(t, err)
	requireUsage(t, fs, 6, 2)

	// Replace with a larger file
	_, _, err = fs.WriteFileSafe("/b", []byte("123456"))
	require.NoError(t, err)
	requireUsage(t, fs, 8, 2)

	_, err = fs.AppendFileReader("/b", strings.NewReader("78"), -1)
	require.NoError(t, err)
	requireUsage(t, fs, 10, 2)

	_, err = fs.AppendFileReader("/dir/c", strings.NewReader("123"), -1)
	require.NoError(t, err)
	requireUsage(t, fs, 13, 3)

	require.Equal(t, int64(2), fs.Remove("/a"))
	requireUsage(t, fs, 11, 2)

	require.Equal(t, int64(-1), fs.Remove("/a"))
	requireUsage(t, fs, 11, 2)

	removed, size := fs.RemoveList("/", ListOptions{Pattern: "/dir/**"})
	require.Equal(t, []string{"/dir/c"}, removed)
	require.Equal(t, int64(3), size)
	requireUsage(t, fs, 8, 1)

	fs.expire()

	requireUsage(t, fs, 18, 2)
}

func TestDiskUsageUnknownChanges(t *testing.T) {
	fs, _ := newUsageDiskFilesystem(t)

	_, _, err := fs.WriteFile("/a", []byte("12345"))
	require.NoError(t, err)
	_, _, err = fs.WriteFile("/b", []byte("12"))
	require.NoError(t, err)
	requireUsage(t, fs, 7, 2)

	// Rename onto an existing file
	require.NoError(t, fs.Rename("/a", "/b"))
	requireUsage(t, fs, 5, 1)

	// Copy onto a new file
	require.NoError(t, fs.Copy("/b", "/c"))
	requireUsage(t, fs, 10, 2)

	// A symlink counts as a file, with the size of the link
	require.NoError(t, fs.Symlink("/c", "/d"))
	info, err := os.Lstat(filepath.Join(fs.root, "d"))
	require.NoError(t, err)
	requireUsage(t, fs, 10+info.Size(), 3)

	require.Equal(t, int64(5), fs.Remove("/d"))
	requireUsage(t, fs, 10, 2)
}

func TestDiskUsageConcurrent(t *testing.T) {
	fs, _ := newUsageDiskFilesystem(t)

	wg := sync.WaitGroup{}

	for i := 0; i < 4; i++ {
		wg.Add(2)

		go func(i int) {
			defer wg.Done()

			for j := 0; j < 100; j++ {
				name := filepath.Join("/", string(rune('a'+i)), string(rune('a'+j%26)))
				fs.WriteFile(name, []byte("1234"))
				fs.Remove(name)
			}
		}(i)

		go func() {
			defer wg.Done()

			for j := 0; j < 100; j++ {
				fs.Size()
				fs.Files()
				if j%10 == 0 {
					fs.expire()
				}
			}
		}()
	}

	wg.Wait()

	// Adjustments that overlapped with a walk are dropped, so the usage might be off
	// until the next walk, but never negative
	size, _ := fs.Size()
	require.GreaterOrEqual(t, size, int64(0))
	require.GreaterOrEqual(t, fs.Files(), int64(0))

	fs.expire()

	requireUsage(t, fs, 0, 0)
}

func TestDiskUsageAdjustmentAfterWalk(t *testing.T) {
	fs, root := newUsageDiskFilesystem(t)

	requireUsage(t, fs, 0, 0)

	// A write that started before a walk and finishes after it
	token := fs.usageToken()
	require.NoError(t, os.WriteFile(filepath.Join(root, "a"), []byte("12345"), 0644))

	fs.expire()
	requireUsage(t, fs, 5, 1)

	// The walk already found the file, so it must not be counted again
	fs.adjustUsage(token, 5, 1)
	requireUsage(t, fs, 5, 1)

	// The usage never becomes negative
	fs.adjustUsage(fs.usageToken(), -10, -2)
	requireUsage(t, fs, 0, 0)
}
