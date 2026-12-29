package fs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// mkdirOld creates the directories and sets their modification time to the given age.
// The deepest directory is touched first, such that the age of the parents stays.
func mkdirOld(t *testing.T, root string, age time.Duration, dirs ...string) {
	t.Helper()

	for _, dir := range dirs {
		require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0755))
	}

	modTime := time.Now().Add(-age)

	for i := len(dirs) - 1; i >= 0; i-- {
		for dir := dirs[i]; dir != "/" && dir != "."; dir = filepath.Dir(dir) {
			require.NoError(t, os.Chtimes(filepath.Join(root, dir), modTime, modTime))
		}
	}
}

func TestDiskRemoveEmptyDirs(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	fs, err := NewRootedDiskFilesystem(RootedDiskConfig{Root: root})
	require.NoError(t, err)

	remover, ok := fs.(EmptyDirRemover)
	require.True(t, ok)

	// An empty directory outside of the filesystem behind a symlink
	require.NoError(t, os.Mkdir(filepath.Join(outside, "target"), 0755))
	require.NoError(t, os.Symlink(filepath.Join(outside, "target"), filepath.Join(root, "link")))

	require.NoError(t, os.MkdirAll(filepath.Join(root, "old/full"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "old/full/file"), []byte("x"), 0644))

	mkdirOld(t, root, time.Hour, "/old/a/b/c", "/old/keep", "/old/full", "/other")
	require.NoError(t, os.Mkdir(filepath.Join(root, "fresh"), 0755))

	keep := func(dir string) bool {
		return dir == "/old/keep"
	}

	// The chain /old/a/b/c is removed completely, although /old/a and /old/a/b only become
	// empty during this run.
	removed := remover.RemoveEmptyDirs(time.Minute, keep)
	require.Equal(t, 4, removed)

	for _, dir := range []string{"old/a", "other"} {
		_, err := os.Stat(filepath.Join(root, dir))
		require.True(t, os.IsNotExist(err), dir)
	}

	for _, dir := range []string{"old", "old/keep", "old/full", "fresh"} {
		info, err := os.Stat(filepath.Join(root, dir))
		require.NoError(t, err, dir)
		require.True(t, info.IsDir(), dir)
	}

	_, err = os.Lstat(filepath.Join(root, "link"))
	require.NoError(t, err)

	_, err = os.Stat(filepath.Join(outside, "target"))
	require.NoError(t, err)

	// Without age and without protection everything empty goes, but not the root
	removed = remover.RemoveEmptyDirs(0, nil)
	require.Equal(t, 2, removed)

	for _, dir := range []string{"old/keep", "fresh"} {
		_, err := os.Stat(filepath.Join(root, dir))
		require.True(t, os.IsNotExist(err), dir)
	}

	data, err := os.ReadFile(filepath.Join(root, "old/full/file"))
	require.NoError(t, err)
	require.Equal(t, "x", string(data))

	// The files are not affected
	files := fs.List("/", ListOptions{})
	require.Len(t, files, 2)

	// An empty filesystem keeps its root
	require.Equal(t, int64(1), fs.Remove("/old/full/file"))
	require.Equal(t, 2, remover.RemoveEmptyDirs(0, nil))

	info, err := os.Stat(root)
	require.NoError(t, err)
	require.True(t, info.IsDir())
}

// TestDiskWriteIntoMissingDir checks that writes create the directory again, in case
// it has been removed after it had been created.
func TestDiskWriteIntoMissingDir(t *testing.T) {
	root := t.TempDir()

	fs, err := NewRootedDiskFilesystem(RootedDiskConfig{Root: root})
	require.NoError(t, err)

	disk := fs.(*diskFilesystem)

	f, err := disk.openFile(filepath.Join(root, "a/b/file"), os.O_WRONLY|os.O_CREATE, 0644)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	_, err = os.Stat(filepath.Join(root, "a/b/file"))
	require.NoError(t, err)
}
