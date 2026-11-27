package api

import (
	"net/http"
	"testing"

	"github.com/datarhei/core/v16/cluster/store"
	"github.com/datarhei/core/v16/http/api"
	"github.com/datarhei/core/v16/restream/app"

	"github.com/stretchr/testify/require"
)

func TestClusterPlayout(t *testing.T) {
	i := newZoneIAM(t)
	i.AddPolicy("alice", "$none", []string{"process"}, "**", []string{"ANY"})
	i.AddPolicy("bob", "$none", []string{"process"}, "**", []string{"read"})

	router, c := getDummyClusterZoneRouter(t, i)

	handler, err := NewCluster(c, i)
	require.NoError(t, err)

	router.GET("/process/:id/playout/:inputid/status", handler.PlayoutStatus)
	router.GET("/process/:id/playout/:inputid/keyframe/*", handler.PlayoutKeyframe)
	router.GET("/process/:id/playout/:inputid/reopen", handler.PlayoutReopenInput)
	router.PUT("/process/:id/playout/:inputid/loop", handler.PlayoutLoop)

	// The process "p" is deployed on the node "n1", which isn't known to the node manager
	require.NoError(t, c.apply(store.OpSetProcessNodeMap, store.CommandSetProcessNodeMap{
		Map: map[string]string{app.NewProcessID("p", "").String(): "n1"},
	}))

	start := api.PlayoutLoopCommand{Command: "start"}

	// No policy
	require.Equal(t, http.StatusForbidden, zoneRequest(t, router, "carol", "GET", "/process/p/playout/in/status", nil).Code)
	require.Equal(t, http.StatusForbidden, zoneRequest(t, router, "carol", "PUT", "/process/p/playout/in/loop", start).Code)

	// Read, but no write
	require.Equal(t, http.StatusNotFound, zoneRequest(t, router, "bob", "GET", "/process/p/playout/in/status", nil).Code)
	require.Equal(t, http.StatusNotFound, zoneRequest(t, router, "bob", "GET", "/process/p/playout/in/keyframe/last.jpg", nil).Code)
	require.Equal(t, http.StatusForbidden, zoneRequest(t, router, "bob", "GET", "/process/p/playout/in/reopen", nil).Code)
	require.Equal(t, http.StatusForbidden, zoneRequest(t, router, "bob", "PUT", "/process/p/playout/in/loop", start).Code)

	// The process isn't deployed
	rec := zoneRequest(t, router, "alice", "GET", "/process/x/playout/in/status", nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "process not found")

	// The node doesn't exist
	rec = zoneRequest(t, router, "alice", "PUT", "/process/p/playout/in/loop", start)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "n1")

	// Invalid loop commands are rejected by the cluster
	require.Equal(t, http.StatusBadRequest, zoneRequest(t, router, "alice", "PUT", "/process/p/playout/in/loop", api.PlayoutLoopCommand{Command: "foobar"}).Code)
	require.Equal(t, http.StatusBadRequest, zoneRequest(t, router, "alice", "PUT", "/process/p/playout/in/loop", "foobar").Code)
}
