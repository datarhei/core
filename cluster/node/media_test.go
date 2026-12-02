package node

import (
	"testing"

	"github.com/datarhei/core/v16/http/api"

	"github.com/stretchr/testify/require"
)

func TestMediaSetFiles(t *testing.T) {
	m := &Media{media: map[string]int64{}}

	// A list with files uses the time of the last modification of each file
	m.set([]string{"/a.ts", "/b.ts"}, []api.MediaEventFile{
		{Name: "/a.ts", Timestamp: 1000},
		{Name: "/b.ts", Timestamp: 2000},
	}, 5000)

	ts, ok := m.get("/a.ts")
	require.True(t, ok)
	require.Equal(t, int64(1000), ts)

	ts, ok = m.get("/b.ts")
	require.True(t, ok)
	require.Equal(t, int64(2000), ts)

	// A list replaces all files
	m.set(nil, []api.MediaEventFile{{Name: "/c.ts", Timestamp: 3000}}, 5000)

	_, ok = m.get("/a.ts")
	require.False(t, ok)

	ts, ok = m.get("/c.ts")
	require.True(t, ok)
	require.Equal(t, int64(3000), ts)
}

func TestMediaSetNames(t *testing.T) {
	m := &Media{media: map[string]int64{}}

	// A list from an older node without files gives all names the time of the list
	m.set([]string{"/a.ts", "/b.ts"}, nil, 5000)

	for _, name := range []string{"/a.ts", "/b.ts"} {
		ts, ok := m.get(name)
		require.True(t, ok)
		require.Equal(t, int64(5000), ts)
	}

	require.ElementsMatch(t, []string{"/a.ts", "/b.ts"}, m.list())
}
