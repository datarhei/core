package fs

import (
	"bytes"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/datarhei/core/v16/io/fs"

	"github.com/stretchr/testify/require"
)

type remoteFile struct {
	data         []byte
	lastModified time.Time
}

// fakeProxy acts as a cluster with the local node "local". The files of the other nodes are in
// files, and newest tells which node has the newest version of a file.
type fakeProxy struct {
	lock   sync.Mutex
	files  map[string]map[string]remoteFile // nodeid -> path -> file
	newest map[string]string                // path -> nodeid
	calls  []string
}

func (p *fakeProxy) call(format string, args ...any) {
	p.lock.Lock()
	defer p.lock.Unlock()

	p.calls = append(p.calls, fmt.Sprintf(format, args...))
}

func (p *fakeProxy) Calls() []string {
	p.lock.Lock()
	defer p.lock.Unlock()

	calls := p.calls
	p.calls = nil

	return calls
}

func (p *fakeProxy) ID() string {
	return "local"
}

func (p *fakeProxy) MediaGetNodeID(prefix, path string) (string, error) {
	p.call("newest %s:%s", prefix, path)

	nodeid, ok := p.newest[path]
	if !ok {
		return "", fmt.Errorf("file not found")
	}

	return nodeid, nil
}

func (p *fakeProxy) NodeFilesystemGetFileInfo(nodeid, prefix, path string) (int64, time.Time, error) {
	p.call("info %s %s:%s", nodeid, prefix, path)

	file, ok := p.files[nodeid][path]
	if !ok {
		return 0, time.Time{}, fmt.Errorf("file not found")
	}

	return int64(len(file.data)), file.lastModified, nil
}

func (p *fakeProxy) NodeFilesystemGetFile(nodeid, prefix, path string, offset int64) (io.ReadCloser, error) {
	p.call("get %s %s:%s %d", nodeid, prefix, path, offset)

	file, ok := p.files[nodeid][path]
	if !ok {
		return nil, fmt.Errorf("file not found")
	}

	return io.NopCloser(bytes.NewReader(file.data[offset:])), nil
}

func newTestClusterFS(t *testing.T, proxy *fakeProxy) Filesystem {
	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/local.txt", []byte("local"))
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/both.txt", []byte("local"))
	require.NoError(t, err)

	return newClusterFS("mem", memfs, proxy)
}

func TestClusterFSLocal(t *testing.T) {
	proxy := &fakeProxy{
		files: map[string]map[string]remoteFile{
			"remote": {"/both.txt": {data: []byte("remote"), lastModified: time.Unix(1000, 0)}},
		},
		newest: map[string]string{"/local.txt": "local", "/both.txt": "local"},
	}

	cfs := newTestClusterFS(t, proxy)

	for _, path := range []string{"/local.txt", "/both.txt"} {
		file := cfs.Open(path)
		require.NotNil(t, file, path)

		data, err := io.ReadAll(file)
		require.NoError(t, err)
		require.NoError(t, file.Close())

		// The newest version is on the local node, it is read without asking any other node
		require.Equal(t, "local", string(data), path)
		require.Equal(t, []string{"newest mem:" + path}, proxy.Calls(), path)
	}
}

func TestClusterFSRemote(t *testing.T) {
	proxy := &fakeProxy{
		files: map[string]map[string]remoteFile{
			"n2": {"/both.txt": {data: []byte("newer remote"), lastModified: time.Unix(2000, 0)}},
			"n3": {"/both.txt": {data: []byte("older remote"), lastModified: time.Unix(1000, 0)}},
		},
		newest: map[string]string{"/both.txt": "n2"},
	}

	cfs := newTestClusterFS(t, proxy)

	file := cfs.Open("/both.txt")
	require.NotNil(t, file)

	stat, err := file.Stat()
	require.NoError(t, err)
	require.Equal(t, int64(12), stat.Size())
	require.Equal(t, time.Unix(2000, 0), stat.ModTime())

	// The newest version is on another node, the local version is not used
	data, err := io.ReadAll(file)
	require.NoError(t, err)
	require.Equal(t, "newer remote", string(data))

	// Seeking reads from the same node
	_, err = file.Seek(6, io.SeekStart)
	require.NoError(t, err)

	data, err = io.ReadAll(file)
	require.NoError(t, err)
	require.Equal(t, "remote", string(data))

	require.NoError(t, file.Close())

	// The node is selected once, info and contents come from that node
	require.Equal(t, []string{
		"newest mem:/both.txt",
		"info n2 mem:/both.txt",
		"get n2 mem:/both.txt 0",
		"get n2 mem:/both.txt 6",
	}, proxy.Calls())
}

func TestClusterFSNotFound(t *testing.T) {
	proxy := &fakeProxy{
		files: map[string]map[string]remoteFile{
			"n2": {},
		},
		newest: map[string]string{"/gone.txt": "local", "/vanished.txt": "n2"},
	}

	cfs := newTestClusterFS(t, proxy)

	// The file isn't in the cluster
	require.Nil(t, cfs.Open("/unknown.txt"))

	// The newest version has been on the local node, but it is gone now
	require.Nil(t, cfs.Open("/gone.txt"))

	// The newest version has been on another node, but it is gone now
	require.Nil(t, cfs.Open("/vanished.txt"))
}
