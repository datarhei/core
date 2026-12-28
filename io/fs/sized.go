package fs

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/datarhei/core/v16/mem"
)

type SizedFilesystem interface {
	Filesystem

	// Resize resizes the filesystem to the new size. Files may need to be deleted.
	Resize(size int64) error
}

type PurgeFilesystem interface {
	// Purge will free up at least size number of bytes and returns the actual
	// freed space in bytes.
	Purge(size int64) int64
}

type sizedFilesystem struct {
	Filesystem

	// Size is the capacity of the filesystem in bytes
	maxSize int64

	// Set true to automatically delete the oldest files until there's
	// enough space to store a new file
	purge bool
}

var _ PurgeFilesystem = &sizedFilesystem{}

func NewSizedFilesystem(fs Filesystem, maxSize int64, purge bool) (SizedFilesystem, error) {
	r := &sizedFilesystem{
		Filesystem: fs,
		maxSize:    maxSize,
		purge:      purge,
	}

	return r, nil
}

func (r *sizedFilesystem) Size() (int64, int64) {
	currentSize, _ := r.Filesystem.Size()

	return currentSize, r.maxSize
}

func (r *sizedFilesystem) Resize(size int64) error {
	currentSize, _ := r.Size()
	if size >= currentSize {
		// If the new size is the same or larger than the current size,
		// nothing to do.
		r.maxSize = size
		return nil
	}

	// If the new size is less than the current size, purge some files.
	r.Purge(currentSize - size)

	r.maxSize = size

	return nil
}

func (r *sizedFilesystem) WriteFileReader(path string, rd io.Reader, sizeHint int) (int64, bool, error) {
	currentSize, maxSize := r.Size()
	if maxSize <= 0 {
		return r.Filesystem.WriteFileReader(path, rd, sizeHint)
	}

	// With a known size, the space can be checked before reading the data and the
	// data doesn't have to be buffered here.
	if sizeHint > 0 {
		size := int64(sizeHint)

		if size > maxSize {
			return -1, false, fmt.Errorf("File is too big")
		}

		if err := r.makeSpace(currentSize, maxSize, size); err != nil {
			return -1, false, err
		}

		return r.Filesystem.WriteFileReader(path, &announcedReader{reader: rd, remaining: size}, sizeHint)
	}

	data := mem.Get()
	defer mem.Put(data)

	size, err := data.ReadFrom(rd)
	if err != nil {
		return -1, false, err
	}

	// reject if the new file is larger than the available space
	if size > maxSize {
		return -1, false, fmt.Errorf("File is too big")
	}

	if err := r.makeSpace(currentSize, maxSize, size); err != nil {
		return -1, false, err
	}

	return r.Filesystem.WriteFileReader(path, data.Reader(), int(size))
}

// makeSpace checks whether size bytes fit into the filesystem. If they don't fit, it
// purges files if purging is enabled.
func (r *sizedFilesystem) makeSpace(currentSize, maxSize, size int64) error {
	// If the the new size is larger than the allowed size, we have to free
	// some space.
	if currentSize+size <= maxSize {
		return nil
	}

	if !r.purge {
		return fmt.Errorf("not enough space on device")
	}

	if r.Purge(size) < size {
		return fmt.Errorf("not enough space on device")
	}

	return nil
}

var errMoreThanAnnounced = errors.New("more data than announced")

// announcedReader reads at most the announced number of bytes from reader. If
// reader has more data, it returns an error, such that the write is rejected.
type announcedReader struct {
	reader    io.Reader
	remaining int64
}

func (a *announcedReader) Read(p []byte) (int, error) {
	if a.remaining <= 0 {
		probe := [1]byte{}

		n, err := a.reader.Read(probe[:])
		if n != 0 {
			return 0, errMoreThanAnnounced
		}

		return 0, err
	}

	if int64(len(p)) > a.remaining {
		p = p[:a.remaining]
	}

	n, err := a.reader.Read(p)
	a.remaining -= int64(n)

	return n, err
}

func (r *sizedFilesystem) WriteFile(path string, data []byte) (int64, bool, error) {
	return r.WriteFileReader(path, bytes.NewBuffer(data), len(data))
}

func (r *sizedFilesystem) WriteFileSafe(path string, data []byte) (int64, bool, error) {
	currentSize, maxSize := r.Size()
	if maxSize <= 0 {
		return r.Filesystem.WriteFile(path, data)
	}

	size := int64(len(data))

	// reject if the new file is larger than the available space
	if size > maxSize {
		return -1, false, fmt.Errorf("File is too big")
	}

	// Calculate the new size of the filesystem
	newSize := currentSize + size

	// If the the new size is larger than the allowed size, we have to free
	// some space.
	if newSize > maxSize {
		if !r.purge {
			return -1, false, fmt.Errorf("not enough space on device")
		}

		if r.Purge(size) < size {
			return -1, false, fmt.Errorf("not enough space on device")
		}
	}

	return r.Filesystem.WriteFileSafe(path, data)
}

func (r *sizedFilesystem) AppendFileReader(path string, rd io.Reader, sizeHint int) (int64, error) {
	currentSize, maxSize := r.Size()
	if maxSize <= 0 {
		return r.Filesystem.AppendFileReader(path, rd, sizeHint)
	}

	if sizeHint > 0 {
		size := int64(sizeHint)

		if err := r.makeSpace(currentSize, maxSize, size); err != nil {
			return -1, err
		}

		return r.Filesystem.AppendFileReader(path, &announcedReader{reader: rd, remaining: size}, sizeHint)
	}

	data := mem.Get()
	defer mem.Put(data)

	size, err := data.ReadFrom(rd)
	if err != nil {
		return -1, err
	}

	if err := r.makeSpace(currentSize, maxSize, size); err != nil {
		return -1, err
	}

	return r.Filesystem.AppendFileReader(path, data.Reader(), int(size))
}

func (r *sizedFilesystem) Purge(size int64) int64 {
	if purger, ok := r.Filesystem.(PurgeFilesystem); ok {
		return purger.Purge(size)
	}

	return 0
}
