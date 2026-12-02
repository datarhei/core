package fs

import (
	"fmt"
	"io"
	gofs "io/fs"
	"time"

	"github.com/datarhei/core/v16/cluster/node"
	"github.com/datarhei/core/v16/io/fs"
)

type Filesystem interface {
	fs.Filesystem
}

// clusterProxy gives access to the files of the nodes in the cluster
type clusterProxy interface {
	// ID returns the ID of the local node
	ID() string

	// MediaGetNodeID returns the ID of the node with the newest version of a file
	MediaGetNodeID(prefix, path string) (string, error)

	// NodeFilesystemGetFileInfo returns the size and the last modification time of a file on a node
	NodeFilesystemGetFileInfo(nodeid, prefix, path string) (int64, time.Time, error)

	// NodeFilesystemGetFile returns the contents of a file on a node, starting at the offset
	NodeFilesystemGetFile(nodeid, prefix, path string, offset int64) (io.ReadCloser, error)
}

type filesystem struct {
	fs.Filesystem

	name  string
	proxy clusterProxy
}

func NewClusterFS(name string, fs fs.Filesystem, proxy *node.Manager) Filesystem {
	if proxy == nil {
		return fs
	}

	return newClusterFS(name, fs, proxy)
}

func newClusterFS(name string, fs fs.Filesystem, proxy clusterProxy) Filesystem {
	f := &filesystem{
		Filesystem: fs,
		name:       name,
		proxy:      proxy,
	}

	return f
}

// Open opens the newest version of the file in the cluster. If the newest version is on the local
// node, it is opened from the local filesystem. Otherwise, it is read from the node that has it.
func (cfs *filesystem) Open(path string) fs.File {
	nodeid, err := cfs.proxy.MediaGetNodeID(cfs.name, path)
	if err != nil {
		return nil
	}

	if nodeid == cfs.proxy.ID() {
		return cfs.Filesystem.Open(path)
	}

	size, lastModified, err := cfs.proxy.NodeFilesystemGetFileInfo(nodeid, cfs.name, path)
	if err != nil {
		return nil
	}

	file := &file{
		getFile: func(offset int64) (io.ReadCloser, error) {
			return cfs.proxy.NodeFilesystemGetFile(nodeid, cfs.name, path, offset)
		},
		name:         path,
		size:         size,
		lastModified: lastModified,
	}

	return file
}

type file struct {
	io.ReadCloser

	getFile      func(offset int64) (io.ReadCloser, error)
	name         string
	size         int64
	lastModified time.Time
}

func (f *file) Read(p []byte) (int, error) {
	if f.ReadCloser == nil {
		data, err := f.getFile(0)
		if err != nil {
			return 0, err
		}

		f.ReadCloser = data
	}

	return f.ReadCloser.Read(p)
}

func (f *file) Close() error {
	if f.ReadCloser == nil {
		return nil
	}

	return f.ReadCloser.Close()
}

func (f *file) Seek(offset int64, whence int) (int64, error) {
	if whence != io.SeekStart {
		return 0, fmt.Errorf("not implemented")
	}

	if f.ReadCloser != nil {
		f.ReadCloser.Close()
		f.ReadCloser = nil
	}

	if f.ReadCloser == nil {
		data, err := f.getFile(offset)
		if err != nil {
			return 0, err
		}

		f.ReadCloser = data
	}

	return offset, nil
}

func (f *file) Name() string {
	return f.name
}

func (f *file) Stat() (fs.FileInfo, error) {
	return f, nil
}

func (f *file) Mode() gofs.FileMode {
	return gofs.FileMode(gofs.ModePerm)
}

func (f *file) Size() int64 {
	return f.size
}

func (f *file) ModTime() time.Time {
	return f.lastModified
}

func (f *file) IsLink() (string, bool) {
	return "", false
}

func (f *file) IsDir() bool {
	return false
}
