package session

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/datarhei/core/v16/io/fs"
	"github.com/datarhei/core/v16/log"
	"github.com/stretchr/testify/require"
)

func createCollector(inactive, session time.Duration, sessionsCh chan<- Session) (*collector, error) {
	return newCollector("test", sessionsCh, nil, true, CollectorConfig{
		InactiveTimeout: inactive,
		SessionTimeout:  session,
	})
}

func TestRegisterSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := createCollector(time.Hour, time.Hour, nil)
		require.Equal(t, nil, err)

		b := c.IsKnownSession("foobar")
		require.Equal(t, false, b)

		c.Register("foobar", "", "", "")

		b = c.IsKnownSession("foobar")
		require.Equal(t, true, b)

		c.Unregister("foobar")

		time.Sleep(2 * time.Second)

		b = c.IsKnownSession("foobar")
		require.Equal(t, false, b)
	})
}

func TestInactiveSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := createCollector(time.Second, time.Hour, nil)
		require.Equal(t, nil, err)

		b := c.IsKnownSession("foobar")
		require.Equal(t, false, b)

		c.Register("foobar", "", "", "")

		b = c.IsKnownSession("foobar")
		require.Equal(t, true, b)

		time.Sleep(3 * time.Second)

		b = c.IsKnownSession("foobar")
		require.Equal(t, false, b)
	})
}

func TestActivateSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := createCollector(time.Second, time.Second, nil)
		require.Equal(t, nil, err)

		b := c.IsKnownSession("foobar")
		require.Equal(t, false, b)

		c.RegisterAndActivate("foobar", "", "", "")

		b = c.IsKnownSession("foobar")
		require.Equal(t, true, b)

		time.Sleep(3 * time.Second)

		b = c.IsKnownSession("foobar")
		require.Equal(t, false, b)
	})
}

func TestIngress(t *testing.T) {
	c, err := createCollector(time.Second, time.Hour, nil)
	require.Equal(t, nil, err)

	c.RegisterAndActivate("foobar", "", "", "")

	c.Ingress("foobar", 1024)

	sessions := c.Active()

	require.Equal(t, 1, len(sessions))
	require.Equal(t, uint64(1024), sessions[0].RxBytes)

	c.stop()
}

func TestEgress(t *testing.T) {
	c, err := createCollector(time.Second, time.Hour, nil)
	require.Equal(t, nil, err)

	c.RegisterAndActivate("foobar", "", "", "")

	c.Egress("foobar", 1024)

	sessions := c.Active()

	require.Equal(t, 1, len(sessions))
	require.Equal(t, uint64(1024), sessions[0].TxBytes)

	c.stop()
}

func TestNbSessions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, err := createCollector(time.Hour, time.Hour, nil)
		require.Equal(t, nil, err)

		nsessions := c.Sessions()
		require.Equal(t, uint64(0), nsessions)

		c.Register("foo", "", "", "")

		nsessions = c.Sessions()
		require.Equal(t, uint64(0), nsessions)

		c.Activate("foo")

		nsessions = c.Sessions()
		require.Equal(t, uint64(1), nsessions)

		c.RegisterAndActivate("bar", "", "", "")

		nsessions = c.Sessions()
		require.Equal(t, uint64(2), nsessions)

		c.stop()

		time.Sleep(2 * time.Second)

		nsessions = c.Sessions()
		require.Equal(t, uint64(0), nsessions)
	})
}

func TestHistoryRestore(t *testing.T) {
	sessions := make(chan Session, 1)

	c, err := createCollector(time.Hour, time.Hour, sessions)
	require.Equal(t, nil, err)

	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/foobar.json", []byte("{}"))
	require.NoError(t, err)

	snapshot, err := NewHistorySource(memfs, "/foobar.json")
	require.NoError(t, err)

	err = c.Restore(snapshot)
	require.NoError(t, err)

	c.RegisterAndActivate("foo", "", "", "")
	c.Close("foo")

	<-sessions
}

func TestHistoryRestoreInvalid(t *testing.T) {
	sessions := make(chan Session, 1)

	c, err := createCollector(time.Hour, time.Hour, sessions)
	require.Equal(t, nil, err)

	memfs, err := fs.NewMemFilesystem(fs.MemConfig{})
	require.NoError(t, err)

	_, _, err = memfs.WriteFile("/foobar.json", []byte(""))
	require.NoError(t, err)

	snapshot, err := NewHistorySource(memfs, "/foobar.json")
	require.NoError(t, err)

	err = c.Restore(snapshot)
	require.Error(t, err)

	c.RegisterAndActivate("foo", "", "", "")
	c.Close("foo")

	<-sessions
}

func TestSessionInitResetsBytes(t *testing.T) {
	s := &session{}

	s.Init("foo", "ref", nil, time.Hour, time.Hour, log.New(""))
	s.Ingress(100)
	s.Egress(1000)
	s.close()

	require.Equal(t, uint64(100), s.rxBytes)
	require.Equal(t, uint64(1000), s.txBytes)
	require.False(t, s.closedAt.IsZero())

	// A session from the pool must not carry the bytes of its previous use
	s.Init("bar", "ref", nil, time.Hour, time.Hour, log.New(""))
	defer s.close()

	require.Equal(t, uint64(0), s.rxBytes)
	require.Equal(t, uint64(0), s.txBytes)
	require.True(t, s.closedAt.IsZero())
}

func TestEgressAfterClose(t *testing.T) {
	c, err := createCollector(time.Hour, time.Hour, nil)
	require.NoError(t, err)
	defer c.stop()

	c.RegisterAndActivate("foo", "", "", "")

	// A handler may still hold a session while it gets closed
	c.lock.session.RLock()
	foo := c.sessions["foo"]
	c.lock.session.RUnlock()

	c.Close("foo")

	require.Eventually(t, func() bool {
		return !c.IsKnownSession("foo")
	}, time.Second, 10*time.Millisecond)

	c.RegisterAndActivate("bar", "", "", "")

	foo.Egress(1000)

	sessions := c.Active()

	require.Len(t, sessions, 1)
	require.Equal(t, "bar", sessions[0].ID)
	require.Equal(t, uint64(0), sessions[0].TxBytes)
}
