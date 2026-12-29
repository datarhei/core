package fs

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/glob"
	"github.com/datarhei/core/v16/log"
)

// DiskConfig is the config required to create a new disk filesystem.
type DiskConfig struct {
	// For logging, optional
	Logger log.Logger
}

// RootedDiskConfig is the config required to create a new rooted disk filesystem.
type RootedDiskConfig struct {
	// Root is the path this filesystem is rooted to
	Root string

	// For logging, optional
	Logger log.Logger
}

// diskFileInfo implements the FileInfo interface
type diskFileInfo struct {
	root  string
	name  string
	mode  os.FileMode
	finfo os.FileInfo
}

func (fi *diskFileInfo) Name() string {
	return fi.name
}

func (fi *diskFileInfo) Size() int64 {
	if fi.finfo.IsDir() {
		return 0
	}

	return fi.finfo.Size()
}

func (fi *diskFileInfo) Mode() fs.FileMode {
	return fi.mode
}

func (fi *diskFileInfo) ModTime() time.Time {
	return fi.finfo.ModTime()
}

func (fi *diskFileInfo) IsLink() (string, bool) {
	if fi.mode&os.ModeSymlink == 0 {
		return fi.name, false
	}

	path, err := os.Readlink(filepath.Join(fi.root, fi.name))
	if err != nil {
		return fi.name, false
	}

	if !strings.HasPrefix(path, fi.root) {
		return fi.name, false
	}

	name := strings.TrimPrefix(path, fi.root)

	if name[0] != os.PathSeparator {
		name = string(os.PathSeparator) + name
	}

	return name, true
}

func (fi *diskFileInfo) IsDir() bool {
	return fi.finfo.IsDir()
}

// diskFile implements the File interface
type diskFile struct {
	root string
	name string
	mode os.FileMode
	file *os.File
}

func (f *diskFile) Name() string {
	return f.name
}

func (f *diskFile) Stat() (FileInfo, error) {
	finfo, err := f.file.Stat()
	if err != nil {
		return nil, err
	}

	dif := &diskFileInfo{
		root:  f.root,
		name:  f.name,
		mode:  f.mode,
		finfo: finfo,
	}

	return dif, nil
}

func (f *diskFile) Close() error {
	return f.file.Close()
}

func (f *diskFile) Read(p []byte) (int, error) {
	return f.file.Read(p)
}

func (f *diskFile) Seek(offset int64, whence int) (int64, error) {
	return f.file.Seek(offset, whence)
}

// diskFilesystem implements the Filesystem interface
type diskFilesystem struct {
	metadata map[string]string
	lock     sync.RWMutex

	root string
	cwd  string

	// The usage of the filesystem, from the last walk and adjusted by the writes and
	// removes through this filesystem since then
	walkLock      sync.Mutex // Only one walk at a time
	usageLock     sync.Mutex // For the fields below
	currentSize   int64
	currentFiles  int64
	lastSizeCheck time.Time
	walking       bool
	walks         uint64 // Number of started walks
	invalidations uint64 // Number of invalidations

	// Logger from the config
	logger log.Logger

	events *event.PubSub
}

// NewDiskFilesystem returns a new filesystem that is backed by the disk filesystem.
// The root is / and the working directory is whatever is returned by os.Getwd(). The value
// of Root in the config will be ignored.
func NewDiskFilesystem(config DiskConfig) (Filesystem, error) {
	fs := &diskFilesystem{
		metadata: make(map[string]string),
		root:     "/",
		cwd:      "/",
		logger:   config.Logger,
	}

	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}

	fs.cwd = cwd

	if len(fs.cwd) == 0 {
		fs.cwd = "/"
	}

	fs.cwd = filepath.Clean(fs.cwd)
	if !filepath.IsAbs(fs.cwd) {
		return nil, fmt.Errorf("the current working directory must be an absolute path")
	}

	if fs.logger == nil {
		fs.logger = log.New("")
	}

	fs.events = event.NewPubSub()

	return fs, nil
}

// NewRootedDiskFilesystem returns a filesystem that is backed by the disk filesystem. The
// root of the filesystem is defined by DiskConfig.Root. The working directory is "/". Root
// must be directory. If it doesn't exist, it will be created
func NewRootedDiskFilesystem(config RootedDiskConfig) (Filesystem, error) {
	fs := &diskFilesystem{
		metadata: make(map[string]string),
		root:     config.Root,
		cwd:      "/",
		logger:   config.Logger,
	}

	if len(fs.root) == 0 {
		fs.root = "/"
	}

	if root, err := filepath.Abs(fs.root); err != nil {
		return nil, err
	} else {
		fs.root = root
	}

	err := os.MkdirAll(fs.root, 0755)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(fs.root)
	if err != nil {
		return nil, ErrNotExist
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("root is not a directory")
	}

	if fs.logger == nil {
		fs.logger = log.New("")
	}

	fs.events = event.NewPubSub()

	return fs, nil
}

func (fs *diskFilesystem) Name() string {
	return "disk"
}

func (fs *diskFilesystem) Type() string {
	return "disk"
}

func (fs *diskFilesystem) Metadata(key string) string {
	fs.lock.RLock()
	defer fs.lock.RUnlock()

	return fs.metadata[key]
}

func (fs *diskFilesystem) SetMetadata(key, data string) {
	fs.lock.Lock()
	defer fs.lock.Unlock()

	fs.metadata[key] = data
}

// diskUsageInterval is how long the usage from a walk is used before the filesystem
// is walked again
const diskUsageInterval = 10 * time.Second

func (fs *diskFilesystem) Size() (int64, int64) {
	size, _ := fs.usage()

	return size, -1
}

// usage returns the size and the number of files of the filesystem. In order not to stress
// the underlying filesystem, it's walked at most every diskUsageInterval. Callers that arrive
// during a walk wait for its result. Files that are written to the disk directly (e.g. by
// ffmpeg) show up after the next walk.
func (fs *diskFilesystem) usage() (int64, int64) {
	fs.walkLock.Lock()
	defer fs.walkLock.Unlock()

	fs.usageLock.Lock()
	if !fs.lastSizeCheck.IsZero() && time.Since(fs.lastSizeCheck) < diskUsageInterval {
		defer fs.usageLock.Unlock()
		return fs.currentSize, fs.currentFiles
	}

	fs.walking = true
	fs.walks++
	invalidations := fs.invalidations
	fs.usageLock.Unlock()

	var size int64 = 0
	var files int64 = 0

	fs.walk(fs.root, func(path string, info os.FileInfo) {
		if info.IsDir() {
			return
		}

		size += info.Size()
		files++
	})

	fs.usageLock.Lock()
	defer fs.usageLock.Unlock()

	fs.walking = false
	fs.currentSize = size
	fs.currentFiles = files

	// An invalidation during the walk might not be reflected by the walk
	if fs.invalidations == invalidations {
		fs.lastSizeCheck = time.Now()
	} else {
		fs.lastSizeCheck = time.Time{}
	}

	return fs.currentSize, fs.currentFiles
}

// usageToken is taken by a write or remove before it changes anything, and later passed to
// adjustUsage.
type usageToken struct {
	walks   uint64
	walking bool
}

func (fs *diskFilesystem) usageToken() usageToken {
	fs.usageLock.Lock()
	defer fs.usageLock.Unlock()

	return usageToken{
		walks:   fs.walks,
		walking: fs.walking,
	}
}

// adjustUsage adjusts the usage from the last walk by a write or remove through this
// filesystem, such that it stays exact until the next walk. If a walk was running or has
// been started since the token was taken, the walk might already reflect the change, and
// the adjustment is dropped. The usage is then off until the next walk at most.
func (fs *diskFilesystem) adjustUsage(token usageToken, size, files int64) {
	fs.usageLock.Lock()
	defer fs.usageLock.Unlock()

	if fs.lastSizeCheck.IsZero() {
		return
	}

	if token.walking || fs.walking || token.walks != fs.walks {
		return
	}

	fs.currentSize = max(fs.currentSize+size, 0)
	fs.currentFiles = max(fs.currentFiles+files, 0)
}

// invalidateUsage makes the next call of usage walk the filesystem, for changes whose effect
// on the usage isn't known.
func (fs *diskFilesystem) invalidateUsage() {
	fs.usageLock.Lock()
	defer fs.usageLock.Unlock()

	fs.lastSizeCheck = time.Time{}
	fs.invalidations++
}

func (fs *diskFilesystem) Purge(size int64) int64 {
	return 0
}

func (fs *diskFilesystem) Files() int64 {
	_, files := fs.usage()

	return files
}

func (fs *diskFilesystem) Symlink(oldname, newname string) error {
	oldname = fs.cleanPath(oldname)
	newname = fs.cleanPath(newname)

	info, err := os.Lstat(oldname)
	if err != nil {
		return ErrNotExist
	}

	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s can't link to another link (%s)", newname, oldname)
	}

	if info.IsDir() {
		return fmt.Errorf("can't symlink directories")
	}

	if err := os.Symlink(oldname, newname); err != nil {
		return err
	}

	fs.invalidateUsage()

	return nil
}

func (fs *diskFilesystem) Open(path string) File {
	path = fs.cleanPath(path)

	df := &diskFile{
		root: fs.root,
		name: strings.TrimPrefix(path, fs.root),
	}

	info, err := os.Lstat(path)
	if err != nil {
		return nil
	}

	df.mode = info.Mode()

	f, err := os.Open(path)
	if err != nil {
		return nil
	}

	df.file = f

	return df
}

func (fs *diskFilesystem) ReadFile(path string) ([]byte, error) {
	path = fs.cleanPath(path)

	return os.ReadFile(path)
}

func (fs *diskFilesystem) WriteFileReader(path string, r io.Reader, sizeHint int) (int64, bool, error) {
	path = fs.cleanPath(path)
	token := fs.usageToken()

	replace := true

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return -1, false, fmt.Errorf("creating file failed: %w", err)
	}

	var f *os.File
	var err error

	var oldSize int64 = 0
	if info, err := os.Lstat(path); err == nil {
		oldSize = info.Size()
	}

	f, err = os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		f, err = fs.openFile(path, os.O_WRONLY|os.O_CREATE, 0644)
		if err != nil {
			return -1, false, fmt.Errorf("creating file failed: %w", err)
		}

		replace = false
	}

	defer f.Close()

	size, err := f.ReadFrom(r)
	if err != nil {
		fs.invalidateUsage()
		return -1, false, fmt.Errorf("reading data failed: %w", err)
	}

	if replace {
		fs.adjustUsage(token, size-oldSize, 0)
	} else {
		fs.adjustUsage(token, size, 1)
	}

	if replace {
		fs.publish("update", path)
	} else {
		fs.publish("create", path)
	}

	return size, !replace, nil
}

func (fs *diskFilesystem) WriteFile(path string, data []byte) (int64, bool, error) {
	return fs.WriteFileReader(path, bytes.NewReader(data), len(data))
}

func (fs *diskFilesystem) WriteFileSafe(path string, data []byte) (int64, bool, error) {
	path = fs.cleanPath(path)
	_, filename := filepath.Split(path)

	tmpfile, err := os.CreateTemp("", filename)
	if err != nil {
		return -1, false, err
	}

	defer os.Remove(tmpfile.Name())

	size, err := tmpfile.Write(data)
	if err != nil {
		return -1, false, err
	}

	if err := tmpfile.Close(); err != nil {
		return -1, false, err
	}

	token := fs.usageToken()
	replace := false
	var oldSize int64 = 0
	if info, err := os.Lstat(path); err == nil {
		replace = true
		oldSize = info.Size()
	}

	// Move without events, because the temporary file is not part of this filesystem
	if err := fs.move(tmpfile.Name(), path); err != nil {
		fs.invalidateUsage()
		return -1, false, err
	}

	if replace {
		fs.adjustUsage(token, int64(size)-oldSize, 0)
	} else {
		fs.adjustUsage(token, int64(size), 1)
	}

	if replace {
		fs.publish("update", path)
	} else {
		fs.publish("create", path)
	}

	return int64(size), !replace, nil
}

func (fs *diskFilesystem) AppendFileReader(path string, r io.Reader, sizeHint int) (int64, error) {
	path = fs.cleanPath(path)

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return -1, fmt.Errorf("creating file failed: %w", err)
	}

	token := fs.usageToken()
	created := true
	if _, err := os.Lstat(path); err == nil {
		created = false
	}

	f, err := fs.openFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return -1, err
	}

	defer f.Close()

	size, err := f.ReadFrom(r)
	if err != nil {
		fs.invalidateUsage()
		return -1, fmt.Errorf("reading data failed: %w", err)
	}

	if created {
		fs.adjustUsage(token, size, 1)
	} else {
		fs.adjustUsage(token, size, 0)
	}

	fs.publish("update", path)

	return size, nil
}

func (fs *diskFilesystem) Rename(src, dst string) error {
	src = fs.cleanPath(src)
	dst = fs.cleanPath(dst)

	return fs.rename(src, dst)
}

func (fs *diskFilesystem) rename(src, dst string) error {
	if src == dst {
		return nil
	}

	err := fs.move(src, dst)

	// The destination might have been replaced
	fs.invalidateUsage()

	if err != nil {
		return err
	}

	fs.publish("create", dst)
	fs.publish("remove", src)

	return nil
}

// move moves the file src to dst without publishing any events. src and dst are
// paths in the host filesystem.
func (fs *diskFilesystem) move(src, dst string) error {
	dir, _ := filepath.Split(dst)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create destination directory: %s: %w", dir, err)
	}

	// First try to rename the file
	if err := os.Rename(src, dst); err == nil {
		return nil
	}

	// If renaming the file fails, copy the data
	if err := fs.copyFile(src, dst); err != nil {
		os.Remove(dst)
		return fmt.Errorf("failed to copy files: %w", err)
	}

	if err := os.Remove(src); err != nil {
		os.Remove(dst)
		return fmt.Errorf("failed to remove source file: %w", err)
	}

	return nil
}

func (fs *diskFilesystem) Copy(src, dst string) error {
	src = fs.cleanPath(src)
	dst = fs.cleanPath(dst)

	return fs.copy(src, dst)
}

func (fs *diskFilesystem) copy(src, dst string) error {
	err := fs.copyFile(src, dst)

	// The destination might have been replaced
	fs.invalidateUsage()

	if err != nil {
		return err
	}

	fs.publish("create", dst)

	return nil
}

// copyFile copies the file src to dst without publishing any events. src and dst are
// paths in the host filesystem.
func (fs *diskFilesystem) copyFile(src, dst string) error {
	source, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("failed to open source file: %w", err)
	}

	dir, _ := filepath.Split(dst)
	if err := os.MkdirAll(dir, 0755); err != nil {
		source.Close()
		return fmt.Errorf("failed to create destination directory: %s: %w", dir, err)
	}

	destination, err := fs.openFile(dst, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0666)
	if err != nil {
		source.Close()
		return fmt.Errorf("failed to create destination file: %w", err)
	}
	defer destination.Close()

	if _, err := io.Copy(destination, source); err != nil {
		source.Close()
		os.Remove(dst)
		return fmt.Errorf("failed to copy data from source to destination: %w", err)
	}

	source.Close()

	return nil
}

// openFile opens the file at path, a path in the host filesystem. If the directory
// of the file doesn't exist, it's created. The directory might have been removed by
// RemoveEmptyDirs between creating it and opening the file.
func (fs *diskFilesystem) openFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag, perm)
	if err == nil || flag&os.O_CREATE == 0 || !os.IsNotExist(err) {
		return f, err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}

	return os.OpenFile(path, flag, perm)
}

func (fs *diskFilesystem) RemoveEmptyDirs(minAge time.Duration, keep func(dir string) bool) int {
	type dir struct {
		path    string
		modTime time.Time
	}

	dirs := []dir{}

	// The modification times are recorded before anything is removed. Removing a
	// directory changes the modification time of its parent.
	filepath.WalkDir(fs.root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}

		// Symlinks are not followed, WalkDir reports them as files.
		if !d.IsDir() || path == fs.root {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		dirs = append(dirs, dir{path: path, modTime: info.ModTime()})

		return nil
	})

	deadline := time.Now().Add(-minAge)
	removed := 0

	// WalkDir reports a directory before its contents, in reverse the contents come first.
	for i := len(dirs) - 1; i >= 0; i-- {
		d := dirs[i]

		if d.modTime.After(deadline) {
			continue
		}

		if keep != nil && keep(fs.eventName(d.path)) {
			continue
		}

		// Fails for a directory that is not empty, e.g. because a file has just been written.
		if err := os.Remove(d.path); err == nil {
			removed++
		}
	}

	if removed != 0 {
		fs.logger.Debug().WithField("dirs", removed).Log("Removed empty directories")
	}

	return removed
}

func (fs *diskFilesystem) MkdirAll(path string, perm os.FileMode) error {
	path = fs.cleanPath(path)

	return os.MkdirAll(path, perm)
}

func (fs *diskFilesystem) Stat(path string) (FileInfo, error) {
	path = fs.cleanPath(path)

	dif := &diskFileInfo{
		root: fs.root,
		name: strings.TrimPrefix(path, fs.root),
	}

	info, err := os.Lstat(path)
	if err != nil {
		return nil, ErrNotExist
	}

	dif.mode = info.Mode()

	if info.Mode()&os.ModeSymlink != 0 {
		info, err = os.Stat(path)
		if err != nil {
			return nil, ErrNotExist
		}
	}

	dif.finfo = info

	return dif, nil
}

func (fs *diskFilesystem) Remove(path string) int64 {
	path = fs.cleanPath(path)
	token := fs.usageToken()

	finfo, err := os.Stat(path)
	if err != nil {
		return -1
	}

	size := finfo.Size()

	islink := false
	if linfo, err := os.Lstat(path); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
		islink = true
	}

	if err := os.Remove(path); err != nil {
		return -1
	}

	if islink {
		// The size is the one of the target, not of the link
		fs.invalidateUsage()
	} else {
		fs.adjustUsage(token, -size, -1)
	}

	fs.publish("remove", path)

	return size
}

func (fs *diskFilesystem) RemoveList(path string, options ListOptions) ([]string, int64) {
	path = fs.cleanPath(path)
	token := fs.usageToken()

	var size int64 = 0
	files := []string{}

	var compiledPattern glob.Glob
	var err error

	if len(options.Pattern) != 0 {
		compiledPattern, err = glob.Compile(options.Pattern, '/')
		if err != nil {
			return nil, 0
		}
	}

	fs.walk(path, func(path string, info os.FileInfo) {
		if path == fs.root {
			return
		}

		name := strings.TrimPrefix(path, fs.root)
		if name[0] != os.PathSeparator {
			name = string(os.PathSeparator) + name
		}

		if info.IsDir() {
			return
		}

		if compiledPattern != nil {
			if !compiledPattern.Match(name) {
				return
			}
		}

		if options.ModifiedStart != nil {
			if info.ModTime().Before(*options.ModifiedStart) {
				return
			}
		}

		if options.ModifiedEnd != nil {
			if info.ModTime().After(*options.ModifiedEnd) {
				return
			}
		}

		if options.SizeMin > 0 {
			if info.Size() < options.SizeMin {
				return
			}
		}

		if options.SizeMax > 0 {
			if info.Size() > options.SizeMax {
				return
			}
		}

		if err := os.Remove(path); err == nil {
			files = append(files, name)
			size += info.Size()
			fs.publish("remove", path)
		}
	})

	fs.adjustUsage(token, -size, -int64(len(files)))

	return files, size
}

func (fs *diskFilesystem) List(path string, options ListOptions) []FileInfo {
	path = fs.cleanPath(path)
	files := []FileInfo{}

	var compiledPattern glob.Glob
	var err error

	if len(options.Pattern) != 0 {
		compiledPattern, err = glob.Compile(options.Pattern, '/')
		if err != nil {
			return nil
		}
	}

	fs.walk(path, func(path string, info os.FileInfo) {
		if path == fs.root {
			return
		}

		name := strings.TrimPrefix(path, fs.root)
		if name[0] != os.PathSeparator {
			name = string(os.PathSeparator) + name
		}

		if info.IsDir() {
			return
		}

		if compiledPattern != nil {
			if !compiledPattern.Match(name) {
				return
			}
		}

		if options.ModifiedStart != nil {
			if info.ModTime().Before(*options.ModifiedStart) {
				return
			}
		}

		if options.ModifiedEnd != nil {
			if info.ModTime().After(*options.ModifiedEnd) {
				return
			}
		}

		if options.SizeMin > 0 {
			if info.Size() < options.SizeMin {
				return
			}
		}

		if options.SizeMax > 0 {
			if info.Size() > options.SizeMax {
				return
			}
		}

		files = append(files, &diskFileInfo{
			root:  fs.root,
			name:  name,
			finfo: info,
		})
	})

	return files
}

func (fs *diskFilesystem) LookPath(file string) (string, error) {
	if strings.Contains(file, "/") {
		file = fs.cleanPath(file)
		err := fs.findExecutable(file)
		if err == nil {
			return file, nil
		}
		return "", ErrNotExist
	}
	path := os.Getenv("PATH")
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			// Unix shell semantics: path element "" means "."
			dir = "."
		}
		path := filepath.Join(dir, file)
		path = fs.cleanPath(path)
		if err := fs.findExecutable(path); err == nil {
			if !filepath.IsAbs(path) {
				return path, ErrNotExist
			}
			return path, nil
		}
	}
	return "", ErrNotExist
}

func (fs *diskFilesystem) findExecutable(file string) error {
	d, err := fs.Stat(file)
	if err != nil {
		return err
	}

	m := d.Mode()
	if m.IsDir() {
		return fmt.Errorf("is a directory")
	}

	if m&0111 != 0 {
		return nil
	}

	return os.ErrPermission
}

func (fs *diskFilesystem) walk(path string, walkfn func(path string, info os.FileInfo)) {
	filepath.Walk(path, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}

		if info.IsDir() {
			walkfn(path, info)
			return nil
		}

		mode := info.Mode()
		if !mode.IsRegular() && mode&os.ModeSymlink == 0 {
			return nil
		}

		walkfn(path, info)

		return nil
	})
}

func (fs *diskFilesystem) cleanPath(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(fs.cwd, path)
	}

	return filepath.Join(fs.root, filepath.Clean(path))
}

// eventName returns the name of the file at path, a path in the host filesystem, as List
// reports it, i.e. relative to the root of the filesystem.
func (fs *diskFilesystem) eventName(path string) string {
	name := strings.TrimPrefix(path, fs.root)
	if len(name) == 0 || name[0] != os.PathSeparator {
		name = string(os.PathSeparator) + name
	}

	return name
}

// publish publishes a media event for the file at path, a path in the host filesystem. The
// timestamp is the time of the last modification of the file, or now for a removed file.
func (fs *diskFilesystem) publish(action, path string) {
	timestamp := time.Now()

	if action != "remove" {
		if info, err := os.Stat(path); err == nil {
			timestamp = info.ModTime()
		}
	}

	fs.events.Publish(event.NewMediaEventWithTime(action, fs.eventName(path), timestamp))
}

func (fs *diskFilesystem) Events() (<-chan event.Event, event.CancelFunc, error) {
	ch, cancel := fs.events.Subscribe()

	return ch, cancel, nil
}

func (fs *diskFilesystem) MediaList() []string {
	files := fs.List("/", ListOptions{})
	list := make([]string, 0, len(files))

	for _, file := range files {
		list = append(list, file.Name())
	}

	return list
}

func (fs *diskFilesystem) MediaFiles() []event.MediaFile {
	files := fs.List("/", ListOptions{})
	list := make([]event.MediaFile, 0, len(files))

	for _, file := range files {
		list = append(list, event.MediaFile{Name: file.Name(), LastModified: file.ModTime()})
	}

	return list
}
