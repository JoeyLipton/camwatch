package pw

import (
	"os"
	"testing"
)

// TestLive talks to the real PipeWire daemon. Run with CAMWATCH_LIVE=1.
func TestLive(t *testing.T) {
	if os.Getenv("CAMWATCH_LIVE") == "" {
		t.Skip("set CAMWATCH_LIVE=1 to talk to the running PipeWire daemon")
	}
	c, err := dial(SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s := newSession(c)
	if err := s.start(); err != nil {
		t.Fatal(err)
	}
	for !s.ready {
		msgs, err := c.recv()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			if err := s.handle(m); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("nodes=%d clients=%d links=%d proxies=%d", len(s.nodes), len(s.clients), len(s.links), len(s.proxies))
	for id, n := range s.nodes {
		t.Logf("node %d class=%q state=%d bound=%v name=%q", id, n.class, n.state, n.proxy != 0, n.props["node.name"])
	}
	for id, c := range s.clients {
		t.Logf("client %d app=%q bin=%q pid=%q secpid=%q", id, c.props["application.name"], c.props["application.process.binary"], c.props["application.process.id"], c.props["pipewire.sec.pid"])
	}
	t.Logf("streams: %+v", s.streams())
}
