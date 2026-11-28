package pw

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeServer is a scripted PipeWire daemon. It answers the handshake,
// announces the globals it is given, replies to binds with Info events, and
// records what the client sent.
type fakeServer struct {
	t       *testing.T
	ln      *net.UnixListener
	path    string
	globals []fakeGlobal
	// info returns the Info event body for a bind of global id, or nil.
	info func(id uint32) []byte

	binds chan bindReq // every bind the client makes
	pongs chan int32
	conns chan *conn // the accepted connection, for scripted events
	split bool       // write messages one byte at a time

	mu sync.Mutex // serializes writes from the server and the test
}

// inject sends a scripted event from the test goroutine.
func (s *fakeServer) inject(c *conn, id uint32, op uint8, body []byte) {
	s.send(c, id, op, body)
}

type fakeGlobal struct {
	id    uint32
	typ   string
	props []string
}

type bindReq struct {
	global, proxy uint32
	typ           string
}

func newFakeServer(t *testing.T, globals []fakeGlobal, info func(uint32) []byte, split bool) *fakeServer {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pipewire-0")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{
		t: t, ln: ln, path: path, globals: globals, info: info,
		binds: make(chan bindReq, 64), pongs: make(chan int32, 8), conns: make(chan *conn, 1),
		split: split,
	}
	t.Cleanup(func() { ln.Close() })
	go s.serve()
	return s
}

func (s *fakeServer) serve() {
	uc, err := s.ln.AcceptUnix()
	if err != nil {
		return
	}
	c := newConn(uc)
	s.conns <- c
	for {
		msgs, err := c.recv()
		if err != nil {
			return
		}
		for _, m := range msgs {
			s.handle(c, m)
		}
	}
}

func (s *fakeServer) send(c *conn, id uint32, op uint8, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.split {
		_ = c.send(id, op, body)
		return
	}
	// Frame by hand and dribble it out to exercise reassembly.
	b := le.AppendUint32(nil, id)
	b = le.AppendUint32(b, uint32(op)<<24|uint32(len(body)))
	b = le.AppendUint32(b, 0)
	b = le.AppendUint32(b, 0)
	b = append(b, body...)
	for i := range b {
		if _, err := c.c.Write(b[i : i+1]); err != nil {
			return
		}
	}
}

func (s *fakeServer) handle(c *conn, m message) {
	p := parseStruct(m.body)
	switch {
	case m.id == idCore && m.opcode == coreGetRegistry:
		for _, g := range s.globals {
			s.send(c, idRegistry, registryEventGlobal, globalEvent(g))
		}
	case m.id == idCore && m.opcode == coreSync:
		id, seq := p.Int(), p.Int()
		var w builder
		w.begin()
		w.Int(id)
		w.Int(seq)
		w.end()
		s.send(c, idCore, coreEventDone, w.b)
	case m.id == idCore && m.opcode == corePong:
		p.Int()
		s.pongs <- p.Int()
	case m.id == idRegistry && m.opcode == registryBind:
		r := bindReq{global: uint32(p.Int()), typ: p.Str()}
		p.Int()
		r.proxy = uint32(p.Int())
		s.binds <- r
		if body := s.info(r.global); body != nil {
			op := uint8(nodeEventInfo)
			s.send(c, r.proxy, op, body)
		}
	}
}

func globalEvent(g fakeGlobal) []byte {
	var w builder
	w.begin()
	w.Int(int32(g.id))
	w.Int(0x1ff)
	w.String(g.typ)
	w.Int(3)
	w.Dict(g.props...)
	w.end()
	return w.b
}

func nodeInfoEvent(id uint32, state int32, props ...string) []byte {
	var w builder
	w.begin()
	w.Int(int32(id))
	w.Int(1)
	w.Int(0)
	w.Long(nodeChangeState | nodeChangeProps)
	w.Int(1)
	w.Int(0)
	w.ID(uint32(state))
	w.None() // error
	w.Dict(props...)
	w.begin() // params
	w.Int(0)
	w.end()
	w.end()
	return w.b
}

func clientInfoEvent(id uint32, props ...string) []byte {
	var w builder
	w.begin()
	w.Int(int32(id))
	w.Long(clientChangeProps)
	w.Dict(props...)
	w.end()
	return w.b
}

// A desktop in the middle of a call: a PulseAudio app recording the mic
// (and an impostor client making the same claim), a native client
// recording a sink monitor (not the mic) and a screencast, and a camera
// stream that is set up but idle.
var callGraph = []fakeGlobal{
	{30, typeClient, []string{"pipewire.sec.pid", "900"}},  // via pipewire-pulse
	{31, typeClient, []string{"pipewire.sec.pid", "1234"}}, // native
	{32, typeClient, []string{"pipewire.sec.pid", "900"}},  // via pipewire-pulse
	{34, typeClient, []string{"pipewire.sec.pid", "777"}},  // a screencast portal
	{40, typeNode, []string{"media.class", "Audio/Source", "node.nick", "Digital Microphone"}},
	{41, typeNode, []string{"media.class", "Stream/Input/Audio", "client.id", "30"}},
	{42, typeNode, []string{"media.class", "Audio/Sink"}},
	{43, typeNode, []string{"media.class", "Stream/Input/Audio", "client.id", "31"}},
	{44, typeNode, []string{"media.class", "Video/Source", "device.id", "12", "media.role", "Camera", "node.description", "Integrated Camera"}},
	{45, typeNode, []string{"media.class", "Stream/Input/Video", "client.id", "31"}},
	{46, typeNode, []string{"media.class", "Video/Source", "node.name", "xdpw_stream", "client.id", "34"}},
	{47, typeNode, []string{"media.class", "Stream/Input/Video", "client.id", "31"}},
	{50, typeLink, []string{"link.output.node", "40", "link.input.node", "41"}},
	{51, typeLink, []string{"link.output.node", "42", "link.input.node", "43"}},
	{52, typeLink, []string{"link.output.node", "44", "link.input.node", "45"}},
	{53, typeLink, []string{"link.output.node", "46", "link.input.node", "47"}},
}

func callInfo(id uint32) []byte {
	switch id {
	case 30, 32:
		return clientInfoEvent(id, "client.api", "pipewire-pulse", "application.name", "Firefox",
			"application.process.binary", "firefox", "application.process.id", "5493")
	case 31:
		return clientInfoEvent(id, "application.name", "obs", "application.process.binary", "obs")
	case 34:
		return clientInfoEvent(id, "application.name", "xdg-desktop-portal-wlr")
	case 41, 43, 47:
		return nodeInfoEvent(id, stateRunning)
	case 45:
		return nodeInfoEvent(id, 2) // idle
	}
	return nil
}

func TestQueryClassifiesStreams(t *testing.T) {
	for _, split := range []bool{false, true} {
		srv := newFakeServer(t, callGraph, callInfo, split)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		got, err := Query(ctx, srv.path)
		cancel()
		if err != nil {
			t.Fatalf("split=%v: Query: %v", split, err)
		}
		want := Graph{
			Streams: []Stream{{
				Media: Microphone, Node: 41, Source: "Digital Microphone", SecPID: 900, Pulse: true,
				App: "Firefox", Binary: "firefox", ClaimedPID: 5493,
			}, {
				Media: Screen, Node: 47, Source: "xdpw_stream", SecPID: 1234, App: "obs", Binary: "obs",
			}},
			// Two PulseAudio clients claim to be firefox 5493.
			Claims: map[Claim]int{{5493, "firefox"}: 2},
		}
		if !got.Equal(want) {
			t.Errorf("split=%v:\n got %+v\nwant %+v", split, got, want)
		}
	}
}

func TestBindsOnlyCaptureStreamsAndClients(t *testing.T) {
	srv := newFakeServer(t, callGraph, callInfo, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Query(ctx, srv.path); err != nil {
		t.Fatal(err)
	}
	// Every bind precedes the reply to the second sync, so all are queued.
	var globals []uint32
	proxies := map[uint32]bool{}
	for len(srv.binds) > 0 {
		b := <-srv.binds
		globals = append(globals, b.global)
		if b.proxy < firstProxy || proxies[b.proxy] {
			t.Errorf("bind of %d used proxy id %d (reserved or reused)", b.global, b.proxy)
		}
		proxies[b.proxy] = true
	}
	slices.Sort(globals)
	if want := []uint32{30, 31, 32, 34, 41, 43, 45, 47}; !slices.Equal(globals, want) {
		t.Errorf("bound %v, want %v", globals, want)
	}
}

// TestWatchFollowsChanges drives a live session: the camera stream starts,
// the mic stream goes away, and a ping is answered.
func TestWatchFollowsChanges(t *testing.T) {
	srv := newFakeServer(t, callGraph, callInfo, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	updates := make(chan Graph, 8)
	done := make(chan error, 1)
	go func() {
		done <- Watch(ctx, srv.path, func(g Graph) error {
			updates <- g
			return nil
		})
	}()
	next := func() Graph {
		select {
		case g := <-updates:
			return g
		case <-ctx.Done():
			t.Fatal("timed out waiting for an update")
			return Graph{}
		}
	}
	nodes := func(g Graph) []uint32 {
		var ids []uint32
		for _, st := range g.Streams {
			ids = append(ids, st.Node)
		}
		return ids
	}

	if got := nodes(next()); !slices.Equal(got, []uint32{41, 47}) {
		t.Fatalf("initial streams %v, want [41 47]", got)
	}
	c := <-srv.conns
	var proxy45 uint32
	for b := range srv.binds {
		if b.global == 45 {
			proxy45 = b.proxy
			break
		}
	}

	// The camera stream starts running.
	srv.inject(c, proxy45, nodeEventInfo, nodeInfoEvent(45, stateRunning))
	g := next()
	if got := nodes(g); !slices.Equal(got, []uint32{41, 45, 47}) {
		t.Fatalf("after camera start: %v, want [41 45 47]", got)
	}
	if s := g.Streams[1]; s.Media != Camera || s.Source != "Integrated Camera" || s.SecPID != 1234 || s.Binary != "obs" {
		t.Errorf("camera stream = %+v", s)
	}

	// The mic stream is destroyed; no PulseAudio claim is relevant any more.
	var w builder
	w.begin()
	w.Int(41)
	w.end()
	srv.inject(c, idRegistry, registryEventGlobalRemove, w.b)
	g = next()
	if got := nodes(g); !slices.Equal(got, []uint32{45, 47}) || len(g.Claims) != 0 {
		t.Fatalf("after mic stop: %v claims %v, want [45 47] and none", got, g.Claims)
	}

	// Pings are answered with the same seq.
	w = builder{}
	w.begin()
	w.Int(idCore)
	w.Int(77)
	w.end()
	srv.inject(c, idCore, coreEventPing, w.b)
	select {
	case seq := <-srv.pongs:
		if seq != 77 {
			t.Errorf("pong seq %d, want 77", seq)
		}
	case <-ctx.Done():
		t.Fatal("no pong")
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Watch returned %v after cancel, want context.Canceled", err)
	}
}

func TestProxyIDsReusedOnlyAfterRemoveID(t *testing.T) {
	s := newSession(&conn{c: discardConn(t)})
	a, _ := s.bind(100, typeClient, 3)
	b, _ := s.bind(101, typeClient, 3)
	if a != firstProxy || b != firstProxy+1 {
		t.Fatalf("first proxies %d %d", a, b)
	}
	var w builder
	w.begin()
	w.Int(int32(a))
	w.end()
	_ = s.coreEvent(coreEventRemoveID, parseStruct(w.b))
	if c, _ := s.bind(102, typeClient, 3); c != a {
		t.Errorf("after RemoveId(%d) the next bind used %d", a, c)
	}
	if d, _ := s.bind(103, typeClient, 3); d != firstProxy+2 {
		t.Errorf("next fresh proxy %d, want %d", d, firstProxy+2)
	}
}

func TestQueryNoServer(t *testing.T) {
	_, err := Query(context.Background(), filepath.Join(t.TempDir(), "nope"))
	if err == nil {
		t.Fatal("Query with no server: no error")
	}
}

func TestServerHangupIsErrClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pw")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.Close()
		}
	}()
	if _, err := Query(context.Background(), path); !errors.Is(err, ErrClosed) {
		t.Errorf("Query after hangup = %v, want ErrClosed", err)
	}
}

// discardConn is a unix socket whose peer reads and drops everything.
func discardConn(t *testing.T) *net.UnixConn {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sink")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 4096)
		for {
			if _, err := c.Read(buf); err != nil {
				return
			}
		}
	}()
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}
