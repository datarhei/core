package fs

import (
	"bytes"
	"fmt"
	"io"
	"reflect"
	"runtime"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
)

var memStorages = []string{"mapof", "map", "swiss"}

// storedFile returns the length and capacity of the data of the file
// that is stored at path.
func storedFile(t *testing.T, filesystem Filesystem, path string) (int, int) {
	t.Helper()

	memfs, ok := filesystem.(*memFilesystem)
	require.True(t, ok)

	file, ok := memfs.storage.Load(path)
	require.True(t, ok)

	data := reflect.ValueOf(file).Elem().FieldByName("data")
	if data.Kind() == reflect.Pointer {
		// *mem.Buffer
		data = data.Elem().FieldByName("data")
	}

	return data.Len(), data.Cap()
}

func TestMemFileDataExactSize(t *testing.T) {
	for _, storage := range memStorages {
		t.Run(storage, func(t *testing.T) {
			fs, err := NewMemFilesystem(MemConfig{Storage: storage})
			require.NoError(t, err)

			for _, size := range []int{0, 1, 100, 70000, 1000000} {
				data := bytes.Repeat([]byte{'x'}, size)

				tests := map[string]struct {
					reader io.Reader
					hint   int
				}{
					"nohint":      {iotest.HalfReader(bytes.NewReader(data)), -1},
					"exacthint":   {iotest.HalfReader(bytes.NewReader(data)), size},
					"largehint":   {iotest.HalfReader(bytes.NewReader(data)), size + 1000},
					"smallhint":   {iotest.HalfReader(bytes.NewReader(data)), size / 2},
					"writefile":   {nil, 0},
					"bytesbuffer": {bytes.NewBuffer(data), -1},
				}

				for name, test := range tests {
					path := fmt.Sprintf("/%s/%d", name, size)

					var n int64
					if test.reader == nil {
						n, _, err = fs.WriteFile(path, data)
					} else {
						n, _, err = fs.WriteFileReader(path, test.reader, test.hint)
					}
					require.NoError(t, err, path)
					require.Equal(t, int64(size), n, path)

					length, capacity := storedFile(t, fs, path)
					require.Equal(t, size, length, path)
					require.Equal(t, size, capacity, path)

					stored, err := fs.ReadFile(path)
					require.NoError(t, err, path)
					require.Equal(t, data, append([]byte{}, stored...), path)
				}
			}
		})
	}
}

func TestMemAppendExactSize(t *testing.T) {
	for _, storage := range memStorages {
		t.Run(storage, func(t *testing.T) {
			fs, err := NewMemFilesystem(MemConfig{Storage: storage})
			require.NoError(t, err)

			_, _, err = fs.WriteFile("/file", bytes.Repeat([]byte{'a'}, 1000))
			require.NoError(t, err)

			n, err := fs.AppendFileReader("/file", iotest.HalfReader(bytes.NewReader(bytes.Repeat([]byte{'b'}, 3000))), -1)
			require.NoError(t, err)
			require.Equal(t, int64(3000), n)

			length, capacity := storedFile(t, fs, "/file")
			require.Equal(t, 4000, length)
			require.Equal(t, 4000, capacity)

			data, err := fs.ReadFile("/file")
			require.NoError(t, err)
			require.Equal(t, append(bytes.Repeat([]byte{'a'}, 1000), bytes.Repeat([]byte{'b'}, 3000)...), data)

			cur, _ := fs.Size()
			require.Equal(t, int64(4000), cur)

			// Appending to a file that doesn't exist creates it
			n, err = fs.AppendFileReader("/new", bytes.NewReader([]byte("12345")), 5)
			require.NoError(t, err)
			require.Equal(t, int64(5), n)

			length, capacity = storedFile(t, fs, "/new")
			require.Equal(t, 5, length)
			require.Equal(t, 5, capacity)
		})
	}
}

// TestMemOpenDoesNotCopy checks that open files don't hold a copy of the file data.
func TestMemOpenDoesNotCopy(t *testing.T) {
	for _, storage := range memStorages {
		t.Run(storage, func(t *testing.T) {
			fs, err := NewMemFilesystem(MemConfig{Storage: storage})
			require.NoError(t, err)

			size := 1024 * 1024

			_, _, err = fs.WriteFile("/file", bytes.Repeat([]byte{'x'}, size))
			require.NoError(t, err)

			files := make([]File, 0, 20)

			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)

			for i := 0; i < cap(files); i++ {
				file := fs.Open("/file")
				require.NotNil(t, file)
				files = append(files, file)
			}

			runtime.ReadMemStats(&after)

			allocated := after.TotalAlloc - before.TotalAlloc
			require.Less(t, allocated, uint64(size), "%d open files allocated %d bytes", len(files), allocated)

			for _, file := range files {
				n, err := io.Copy(io.Discard, file)
				require.NoError(t, err)
				require.Equal(t, int64(size), n)
				file.Close()
			}
		})
	}
}

func TestMemReaderKeepsContent(t *testing.T) {
	changes := map[string]func(t *testing.T, fs Filesystem){
		"overwrite": func(t *testing.T, fs Filesystem) {
			_, _, err := fs.WriteFile("/file", []byte("yyyyy"))
			require.NoError(t, err)
		},
		"append": func(t *testing.T, fs Filesystem) {
			_, err := fs.AppendFileReader("/file", bytes.NewReader([]byte("yyyyy")), -1)
			require.NoError(t, err)
		},
		"remove": func(t *testing.T, fs Filesystem) {
			require.Equal(t, int64(5), fs.Remove("/file"))
		},
		"rename": func(t *testing.T, fs Filesystem) {
			require.NoError(t, fs.Rename("/file", "/other"))
		},
		"copyover": func(t *testing.T, fs Filesystem) {
			_, _, err := fs.WriteFile("/other", []byte("yyyyy"))
			require.NoError(t, err)
			require.NoError(t, fs.Copy("/other", "/file"))
		},
		"purge": func(t *testing.T, fs Filesystem) {
			require.Equal(t, int64(5), fs.(PurgeFilesystem).Purge(5))
		},
	}

	for _, storage := range memStorages {
		for name, change := range changes {
			t.Run(storage+"/"+name, func(t *testing.T) {
				fs, err := NewMemFilesystem(MemConfig{Storage: storage})
				require.NoError(t, err)

				_, _, err = fs.WriteFile("/file", []byte("xxxxx"))
				require.NoError(t, err)

				file := fs.Open("/file")
				require.NotNil(t, file)

				// Read a part before and the rest after the change
				p := make([]byte, 2)
				_, err = io.ReadFull(file, p)
				require.NoError(t, err)

				change(t, fs)

				rest, err := io.ReadAll(file)
				require.NoError(t, err)
				require.Equal(t, "xxxxx", string(p)+string(rest))

				require.NoError(t, file.Close())
			})
		}
	}
}

func TestMemOpenSymlink(t *testing.T) {
	fs, err := NewMemFilesystem(MemConfig{})
	require.NoError(t, err)

	_, _, err = fs.WriteFile("/file", []byte("xxxxx"))
	require.NoError(t, err)

	require.NoError(t, fs.Symlink("/file", "/link"))

	file := fs.Open("/link")
	require.NotNil(t, file)

	_, _, err = fs.WriteFile("/file", []byte("yyyyy"))
	require.NoError(t, err)

	data, err := io.ReadAll(file)
	require.NoError(t, err)
	require.Equal(t, "xxxxx", string(data))

	data, err = fs.ReadFile("/link")
	require.NoError(t, err)
	require.Equal(t, "yyyyy", string(data))
}

func TestMemCopyIsIndependent(t *testing.T) {
	for _, storage := range memStorages {
		t.Run(storage, func(t *testing.T) {
			fs, err := NewMemFilesystem(MemConfig{Storage: storage})
			require.NoError(t, err)

			_, _, err = fs.WriteFile("/src", []byte("xxxxx"))
			require.NoError(t, err)

			require.NoError(t, fs.Copy("/src", "/dst"))

			_, _, err = fs.WriteFile("/src", []byte("yyyyy"))
			require.NoError(t, err)

			_, err = fs.AppendFileReader("/src", bytes.NewReader([]byte("zz")), -1)
			require.NoError(t, err)

			fs.Remove("/src")

			data, err := fs.ReadFile("/dst")
			require.NoError(t, err)
			require.Equal(t, "xxxxx", string(data))

			cur, _ := fs.Size()
			require.Equal(t, int64(5), cur)
		})
	}
}

func TestMemReadFileReturnsCopy(t *testing.T) {
	for _, storage := range memStorages {
		t.Run(storage, func(t *testing.T) {
			fs, err := NewMemFilesystem(MemConfig{Storage: storage})
			require.NoError(t, err)

			_, _, err = fs.WriteFile("/file", []byte("xxxxx"))
			require.NoError(t, err)

			data, err := fs.ReadFile("/file")
			require.NoError(t, err)

			data[0] = 'y'

			data, err = fs.ReadFile("/file")
			require.NoError(t, err)
			require.Equal(t, "xxxxx", string(data))

			file := fs.Open("/file")
			require.NotNil(t, file)

			data, err = io.ReadAll(file)
			require.NoError(t, err)
			require.Equal(t, "xxxxx", string(data))
		})
	}
}

func TestMemWriteIncomplete(t *testing.T) {
	fs, err := NewMemFilesystem(MemConfig{})
	require.NoError(t, err)

	_, _, err = fs.WriteFile("/file", []byte("xxxxx"))
	require.NoError(t, err)

	for _, hint := range []int{-1, 10} {
		_, _, err = fs.WriteFileReader("/file", iotest.TimeoutReader(bytes.NewReader([]byte("yyyyyyyyyy"))), hint)
		require.Error(t, err)

		data, err := fs.ReadFile("/file")
		require.NoError(t, err)
		require.Equal(t, "xxxxx", string(data))

		_, err = fs.AppendFileReader("/file", iotest.TimeoutReader(bytes.NewReader([]byte("yyyyyyyyyy"))), hint)
		require.Error(t, err)

		data, err = fs.ReadFile("/file")
		require.NoError(t, err)
		require.Equal(t, "xxxxx", string(data))

		cur, _ := fs.Size()
		require.Equal(t, int64(5), cur)
	}
}

// TestMemConcurrentReadWrite writes files that consist of a single repeated byte,
// while others read them. A reader must always see a complete version of a file.
func TestMemConcurrentReadWrite(t *testing.T) {
	for _, storage := range memStorages {
		t.Run(storage, func(t *testing.T) {
			fs, err := NewMemFilesystem(MemConfig{Storage: storage})
			require.NoError(t, err)

			paths := []string{"/a", "/b", "/c"}

			wg := sync.WaitGroup{}

			for w := 0; w < 4; w++ {
				wg.Add(1)
				go func(w int) {
					defer wg.Done()

					for i := 0; i < 500; i++ {
						path := paths[i%len(paths)]
						data := bytes.Repeat([]byte{byte('a' + (w+i)%26)}, 1000+i)

						switch i % 5 {
						case 0, 1:
							fs.WriteFileReader(path, bytes.NewReader(data), -1)
						case 2:
							fs.WriteFileReader(path, bytes.NewReader(data), len(data))
						case 3:
							fs.Copy(paths[(i+1)%len(paths)], path)
						case 4:
							fs.Remove(path)
						}
					}
				}(w)
			}

			for r := 0; r < 4; r++ {
				wg.Add(1)
				go func() {
					defer wg.Done()

					for i := 0; i < 2000; i++ {
						path := paths[i%len(paths)]

						file := fs.Open(path)
						if file == nil {
							continue
						}

						data, err := io.ReadAll(file)
						file.Close()

						require.NoError(t, err)
						if len(data) == 0 {
							continue
						}

						require.Equal(t, bytes.Repeat(data[:1], len(data)), data)
					}
				}()
			}

			wg.Wait()

			// The accounted size must match the files that are left
			var size int64
			for _, path := range paths {
				if info, err := fs.Stat(path); err == nil {
					size += info.Size()
				}
			}

			cur, _ := fs.Size()
			require.Equal(t, size, cur)
		})
	}
}

func BenchmarkMemOpen(b *testing.B) {
	fs, err := NewMemFilesystem(MemConfig{})
	require.NoError(b, err)

	_, _, err = fs.WriteFile("/file", bytes.Repeat([]byte{'x'}, 1024*1024))
	require.NoError(b, err)

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		file := fs.Open("/file")
		io.Copy(io.Discard, file)
		file.Close()
	}
}
