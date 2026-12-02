package fs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/datarhei/core/v16/event"
	"github.com/datarhei/core/v16/log"
	"github.com/datarhei/core/v16/mem"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type S3Config struct {
	// Namee is the name of the filesystem
	Name            string
	Endpoint        string
	AccessKeyID     string
	SecretAccessKey string
	Region          string
	Bucket          string
	UseSSL          bool

	Logger log.Logger
}

type s3Filesystem struct {
	metadata map[string]string
	metaLock sync.RWMutex

	name string

	endpoint        string
	accessKeyID     string
	secretAccessKey string
	region          string
	bucket          string
	useSSL          bool

	client *minio.Client

	logger log.Logger
}

var fakeDirEntry = "..."

func NewS3Filesystem(config S3Config) (Filesystem, error) {
	fs := &s3Filesystem{
		metadata:        make(map[string]string),
		name:            config.Name,
		endpoint:        config.Endpoint,
		accessKeyID:     config.AccessKeyID,
		secretAccessKey: config.SecretAccessKey,
		region:          config.Region,
		bucket:          config.Bucket,
		useSSL:          config.UseSSL,
		logger:          config.Logger,
	}

	if fs.logger == nil {
		fs.logger = log.New("")
	}

	client, err := minio.New(fs.endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(fs.accessKeyID, fs.secretAccessKey, ""),
		Region: fs.region,
		Secure: fs.useSSL,
	})

	if err != nil {
		return nil, fmt.Errorf("can't connect to s3 endpoint %s: %w", fs.endpoint, err)
	}

	fs.logger = fs.logger.WithFields(log.Fields{
		"name":     fs.name,
		"type":     "s3",
		"bucket":   fs.bucket,
		"region":   fs.region,
		"endpoint": fs.endpoint,
	})

	fs.logger.Debug().Log("Connected")

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(30*time.Second))
	defer cancel()

	exists, err := client.BucketExists(ctx, fs.bucket)
	if err != nil {
		fs.logger.WithError(err).Log("Can't access bucket")
		return nil, fmt.Errorf("can't access bucket %s: %w", fs.bucket, err)
	}

	if exists {
		fs.logger.Debug().Log("Bucket already exists")
	} else {
		fs.logger.Debug().Log("Bucket doesn't exists")
		err = client.MakeBucket(ctx, fs.bucket, minio.MakeBucketOptions{Region: fs.region})
		if err != nil {
			fs.logger.WithError(err).Log("Can't create bucket")
			return nil, fmt.Errorf("can't create bucket %s: %w", fs.bucket, err)
		} else {
			fs.logger.Debug().Log("Bucket created")
		}
	}

	fs.client = client

	return fs, nil
}

func (fs *s3Filesystem) Name() string {
	return fs.name
}

func (fs *s3Filesystem) Type() string {
	return "s3"
}

func (fs *s3Filesystem) Metadata(key string) string {
	fs.metaLock.RLock()
	defer fs.metaLock.RUnlock()

	return fs.metadata[key]
}

func (fs *s3Filesystem) SetMetadata(key, data string) {
	fs.metaLock.Lock()
	defer fs.metaLock.Unlock()

	fs.metadata[key] = data
}

func (fs *s3Filesystem) Size() (int64, int64) {
	return 0, -1
}

func (fs *s3Filesystem) Files() int64 {
	return 0
}

func (fs *s3Filesystem) Symlink(oldname, newname string) error {
	return fmt.Errorf("not implemented")
}

func (fs *s3Filesystem) Stat(path string) (FileInfo, error) {
	path = fs.cleanPath(path)

	if len(path) == 0 {
		return &s3FileInfo{
			name:         "/",
			size:         0,
			dir:          true,
			lastModified: time.Now(),
		}, nil
	}

	ctx := context.Background()

	object, err := fs.client.GetObject(ctx, fs.bucket, path, minio.GetObjectOptions{})
	if err != nil {
		if fs.isDir(path) {
			return &s3FileInfo{
				name:         "/" + path,
				size:         0,
				dir:          true,
				lastModified: time.Now(),
			}, nil
		}

		fs.logger.Debug().WithField("key", path).WithError(err).Log("Not found")
		return nil, err
	}

	defer object.Close()

	stat, err := object.Stat()
	if err != nil {
		if fs.isDir(path) {
			return &s3FileInfo{
				name:         "/" + path,
				size:         0,
				dir:          true,
				lastModified: time.Now(),
			}, nil
		}

		fs.logger.Debug().WithField("key", path).WithError(err).Log("Stat failed")
		return nil, err
	}

	return &s3FileInfo{
		name:         "/" + stat.Key,
		size:         stat.Size,
		lastModified: stat.LastModified,
	}, nil
}

func (fs *s3Filesystem) Open(path string) File {
	path = fs.cleanPath(path)
	ctx := context.Background()

	object, err := fs.client.GetObject(ctx, fs.bucket, path, minio.GetObjectOptions{})
	if err != nil {
		fs.logger.Debug().WithField("key", path).Log("Not found")
		return nil
	}

	stat, err := object.Stat()
	if err != nil {
		fs.logger.Debug().WithField("key", path).Log("Stat failed")
		return nil
	}

	file := &s3File{
		data:         object,
		name:         "/" + stat.Key,
		size:         stat.Size,
		lastModified: stat.LastModified,
	}

	fs.logger.Debug().WithField("key", stat.Key).Log("Opened")

	return file
}

func (fs *s3Filesystem) ReadFile(path string) ([]byte, error) {
	path = fs.cleanPath(path)
	file := fs.Open(path)
	if file == nil {
		return nil, ErrNotExist
	}

	defer file.Close()

	buf := mem.Get() // here we take out a buffer for good

	_, err := buf.ReadFrom(file)
	if err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func (fs *s3Filesystem) write(path string, r io.Reader) (int64, bool, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	overwrite := false

	_, err := fs.client.StatObject(ctx, fs.bucket, path, minio.StatObjectOptions{})
	if err == nil {
		overwrite = true
	}

	var size int64 = -1
	sizer, ok := r.(Sizer)
	if ok {
		size = sizer.Size()
	}

	disableMultipart := false
	var partSize uint64 = 0
	if size == -1 {
		partSize = (16 * 1024 * 1024)
	} else {
		if size < (32 * 1024 * 1024) {
			disableMultipart = true
		}
	}

	info, err := fs.client.PutObject(ctx, fs.bucket, path, r, size, minio.PutObjectOptions{
		UserMetadata:            map[string]string{},
		UserTags:                map[string]string{},
		Progress:                nil,
		ContentType:             "",
		ContentEncoding:         "",
		ContentDisposition:      "",
		ContentLanguage:         "",
		CacheControl:            "",
		Mode:                    "",
		RetainUntilDate:         time.Time{},
		ServerSideEncryption:    nil,
		NumThreads:              0,
		StorageClass:            "",
		WebsiteRedirectLocation: "",
		PartSize:                partSize,
		LegalHold:               "",
		SendContentMd5:          false,
		DisableContentSha256:    false,
		DisableMultipart:        disableMultipart,
		Internal:                minio.AdvancedPutOptions{},
	})
	if err != nil {
		fs.logger.WithError(err).WithField("key", path).Log("Failed to store file")
		return -1, false, err
	}

	fs.logger.Debug().WithFields(log.Fields{
		"key":       path,
		"overwrite": overwrite,
	}).Log("Stored")

	return info.Size, !overwrite, nil
}

func (fs *s3Filesystem) WriteFileReader(path string, r io.Reader, size int) (int64, bool, error) {
	path = fs.cleanPath(path)
	return fs.write(path, r)
}

func (fs *s3Filesystem) WriteFile(path string, data []byte) (int64, bool, error) {
	return fs.WriteFileReader(path, bytes.NewReader(data), len(data))
}

func (fs *s3Filesystem) WriteFileSafe(path string, data []byte) (int64, bool, error) {
	return fs.WriteFileReader(path, bytes.NewReader(data), len(data))
}

func (fs *s3Filesystem) AppendFileReader(path string, r io.Reader, sizeHint int) (int64, error) {
	path = fs.cleanPath(path)

	ctx := context.Background()

	object, err := fs.client.GetObject(ctx, fs.bucket, path, minio.GetObjectOptions{})
	if err != nil {
		size, _, err := fs.write(path, r)
		return size, err
	}

	buffer := mem.Get()
	defer mem.Put(buffer)

	buffer.ReadFrom(object)
	buffer.ReadFrom(r)

	size, _, err := fs.write(path, buffer.Reader())
	return size, err
}

func (fs *s3Filesystem) Rename(src, dst string) error {
	src = fs.cleanPath(src)
	dst = fs.cleanPath(dst)

	err := fs.Copy(src, dst)
	if err != nil {
		return err
	}

	res := fs.Remove(src)
	if res == -1 {
		return fmt.Errorf("failed to remove source file: %s", src)
	}

	return nil
}

func (fs *s3Filesystem) Copy(src, dst string) error {
	src = fs.cleanPath(src)
	dst = fs.cleanPath(dst)

	ctx := context.Background()

	_, err := fs.client.CopyObject(ctx, minio.CopyDestOptions{
		Bucket: fs.bucket,
		Object: dst,
	}, minio.CopySrcOptions{
		Bucket: fs.bucket,
		Object: src,
	})

	return err
}

func (fs *s3Filesystem) MkdirAll(path string, perm os.FileMode) error {
	if path == "/" {
		return nil
	}

	info, err := fs.Stat(path)
	if err == nil {
		if !info.IsDir() {
			return ErrExist
		}

		return nil
	}

	path = filepath.Join(path, fakeDirEntry)

	_, _, err = fs.write(path, strings.NewReader(""))
	if err != nil {
		return fmt.Errorf("can't create directory")
	}

	return nil
}

func (fs *s3Filesystem) Remove(path string) int64 {
	path = fs.cleanPath(path)

	ctx := context.Background()

	stat, err := fs.client.StatObject(ctx, fs.bucket, path, minio.StatObjectOptions{})
	if err != nil {
		fs.logger.Debug().WithField("key", path).Log("Not found")
		return -1
	}

	err = fs.client.RemoveObject(ctx, fs.bucket, path, minio.RemoveObjectOptions{
		GovernanceBypass: true,
	})
	if err != nil {
		fs.logger.WithError(err).WithField("key", stat.Key).Log("Failed to delete file")
		return -1
	}

	fs.logger.Debug().WithField("key", stat.Key).Log("Deleted")

	return stat.Size
}

func (fs *s3Filesystem) RemoveList(path string, options ListOptions) ([]string, int64) {
	fs.logger.Warn().Log("Removing files with pattern is not supported")
	return nil, 0

	/*
	   path = fs.cleanPath(path)

	   ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	   defer cancel()

	   var totalSize int64 = 0
	   files := []string{}
	   recursive := false

	   var compiledPattern glob.Glob
	   var err error

	   	if len(options.Pattern) != 0 {
	   		compiledPattern, err = glob.Compile(options.Pattern, '/')
	   		if err != nil {
	   			return nil, 0
	   		}

	   		if strings.Contains(options.Pattern, "**") {
	   			recursive = true
	   		}
	   	}

	   recursive = true

	   objectsCh := make(chan minio.ObjectInfo)

	   // Send object names that are needed to be removed to objectsCh

	   	go func() {
	   		defer close(objectsCh)

	   		for object := range fs.client.ListObjects(ctx, fs.bucket, minio.ListObjectsOptions{
	   			WithVersions: false,
	   			WithMetadata: false,
	   			Prefix:       path,
	   			Recursive:    recursive,
	   			MaxKeys:      0,
	   			StartAfter:   "",
	   			UseV1:        false,
	   		}) {
	   			if object.Err != nil {
	   				fs.logger.WithError(object.Err).Log("Listing object failed")
	   				continue
	   			}
	   			key := "/" + object.Key
	   			if strings.HasSuffix(key, "/"+fakeDirEntry) {
	   				// filter out fake directory entries (see MkdirAll)
	   				continue
	   			}

	   			if compiledPattern != nil {
	   				if !compiledPattern.Match(key) {
	   					continue
	   				}
	   			}

	   			if options.ModifiedStart != nil {
	   				if object.LastModified.Before(*options.ModifiedStart) {
	   					continue
	   				}
	   			}

	   			if options.ModifiedEnd != nil {
	   				if object.LastModified.After(*options.ModifiedEnd) {
	   					continue
	   				}
	   			}

	   			if options.SizeMin > 0 {
	   				if object.Size < options.SizeMin {
	   					continue
	   				}
	   			}

	   			if options.SizeMax > 0 {
	   				if object.Size > options.SizeMax {
	   					continue
	   				}
	   			}

	   			totalSize += object.Size
	   			objectsCh <- object

	   			files = append(files, key)
	   		}
	   	}()

	   	for err := range fs.client.RemoveObjects(context.Background(), fs.bucket, objectsCh, minio.RemoveObjectsOptions{
	   		GovernanceBypass: true,
	   	}) {

	   		fs.logger.WithError(err.Err).WithField("key", err.ObjectName).Log("Deleting object failed")
	   	}

	   fs.logger.Debug().Log("Deleted all files")

	   return files, totalSize
	*/
}

func (fs *s3Filesystem) List(path string, options ListOptions) []FileInfo {
	fs.logger.Warn().Log("Listing files is not supported")
	return nil

	/*
	   path = fs.cleanPath(path)

	   var compiledPattern glob.Glob
	   var err error
	   recursive := false

	   	if len(options.Pattern) != 0 {
	   		compiledPattern, err = glob.Compile(options.Pattern, '/')
	   		if err != nil {
	   			return nil
	   		}

	   		if strings.Contains(options.Pattern, "**") {
	   			recursive = true
	   		}
	   	}

	   recursive = true

	   files := []FileInfo{}

	   ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	   defer cancel()

	   	ch := fs.client.ListObjects(ctx, fs.bucket, minio.ListObjectsOptions{
	   		WithVersions: false,
	   		WithMetadata: false,
	   		Prefix:       path,
	   		Recursive:    recursive,
	   		MaxKeys:      0,
	   		StartAfter:   "",
	   		UseV1:        false,
	   	})

	   	for object := range ch {
	   		if object.Err != nil {
	   			fs.logger.WithError(object.Err).Log("Listing object failed")
	   			continue
	   		}

	   		key := "/" + object.Key
	   		if strings.HasSuffix(key, "/"+fakeDirEntry) {
	   			// filter out fake directory entries (see MkdirAll)
	   			continue
	   		}

	   		if compiledPattern != nil {
	   			if !compiledPattern.Match(key) {
	   				continue
	   			}
	   		}

	   		if options.ModifiedStart != nil {
	   			if object.LastModified.Before(*options.ModifiedStart) {
	   				continue
	   			}
	   		}

	   		if options.ModifiedEnd != nil {
	   			if object.LastModified.After(*options.ModifiedEnd) {
	   				continue
	   			}
	   		}

	   		if options.SizeMin > 0 {
	   			if object.Size < options.SizeMin {
	   				continue
	   			}
	   		}

	   		if options.SizeMax > 0 {
	   			if object.Size > options.SizeMax {
	   				continue
	   			}
	   		}

	   		f := &s3FileInfo{
	   			name:         key,
	   			size:         object.Size,
	   			lastModified: object.LastModified,
	   		}

	   		files = append(files, f)
	   	}

	   return files
	*/
}

func (fs *s3Filesystem) LookPath(file string) (string, error) {
	if strings.Contains(file, "/") {
		file = fs.cleanPath(file)
		info, err := fs.Stat(file)
		if err == nil {
			if !info.Mode().IsRegular() {
				return file, ErrNotExist
			}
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
		if info, err := fs.Stat(path); err == nil {
			if !filepath.IsAbs(path) {
				return path, ErrNotExist
			}
			if !info.Mode().IsRegular() {
				return path, ErrNotExist
			}
			return path, nil
		}
	}
	return "", ErrNotExist
}

func (fs *s3Filesystem) isDir(path string) bool {
	if !strings.HasSuffix(path, "/") {
		path = path + "/" + fakeDirEntry
	}

	if path == "/"+fakeDirEntry {
		return true
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err := fs.client.StatObject(ctx, fs.bucket, path, minio.StatObjectOptions{})
	return err == nil
}

func (fs *s3Filesystem) cleanPath(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join("/", path)
	}

	path = strings.TrimSuffix(path, "/"+fakeDirEntry)

	return filepath.Join("/", filepath.Clean(path))[1:]
}

func (fs *s3Filesystem) Events() (<-chan event.Event, event.CancelFunc, error) {
	return nil, func() {}, fmt.Errorf("events are not implemented for this filesystem")
}

func (fs *s3Filesystem) MediaList() []string {
	return nil
}

func (fs *s3Filesystem) MediaFiles() []event.MediaFile {
	return nil
}

type s3FileInfo struct {
	name         string
	size         int64
	dir          bool
	lastModified time.Time
}

func (f *s3FileInfo) Name() string {
	return f.name
}

func (f *s3FileInfo) Size() int64 {
	return f.size
}

func (f *s3FileInfo) Mode() os.FileMode {
	return fs.FileMode(fs.ModePerm)
}

func (f *s3FileInfo) ModTime() time.Time {
	return f.lastModified
}

func (f *s3FileInfo) IsLink() (string, bool) {
	return "", false
}

func (f *s3FileInfo) IsDir() bool {
	return f.dir
}

type s3File struct {
	data         io.ReadSeekCloser
	name         string
	size         int64
	lastModified time.Time
}

func (f *s3File) Name() string {
	return f.name
}

func (f *s3File) Stat() (FileInfo, error) {
	return &s3FileInfo{
		name:         f.name,
		size:         f.size,
		lastModified: f.lastModified,
	}, nil
}

func (f *s3File) Read(p []byte) (int, error) {
	return f.data.Read(p)
}

func (f *s3File) Seek(offset int64, whence int) (int64, error) {
	return f.data.Seek(offset, whence)
}

func (f *s3File) Close() error {
	return f.data.Close()
}
