// Package pw is a minimal client for PipeWire's native protocol. It
// subscribes to the registry and reports the capture streams that are
// currently pulling from a camera or a microphone, with the client that owns
// each one.
//
// It speaks just enough of the protocol for that: Core hello/sync/pong,
// Registry globals, and Info events of the Client and Node objects it binds.
// It never creates objects or maps shared memory.
package pw

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Interface type names.
const (
	typeNode   = "PipeWire:Interface:Node"
	typeClient = "PipeWire:Interface:Client"
	typeLink   = "PipeWire:Interface:Link"
)

// Interface versions this client speaks (pipewire/core.h, node.h, client.h).
const (
	versionCore     = 4
	versionRegistry = 3
	versionClient   = 3
	versionNode     = 3
)

// Opcodes (pipewire/core.h, client.h, node.h).
const (
	coreHello       = 1
	coreSync        = 2
	corePong        = 3
	coreGetRegistry = 5

	coreEventDone     = 1
	coreEventPing     = 2
	coreEventError    = 3
	coreEventRemoveID = 4

	clientUpdateProperties = 2
	clientEventInfo        = 0

	registryBind              = 1
	registryEventGlobal       = 0
	registryEventGlobalRemove = 1

	nodeEventInfo = 0
)

// Fixed proxy ids: the core and client objects exist on every connection.
const (
	idCore     = 0
	idClient   = 1
	idRegistry = 2
	firstProxy = 3
)

// Change-mask bits of Info events.
const (
	clientChangeProps = 1 << 0
	nodeChangeState   = 1 << 2
	nodeChangeProps   = 1 << 3
)

// stateRunning is PW_NODE_STATE_RUNNING: the node is processing data.
const stateRunning = 3

// Media classes.
const (
	classAudioCapture = "Stream/Input/Audio"
	classVideoCapture = "Stream/Input/Video"
)

// Media is what a capture stream records.
type Media uint8

const (
	Microphone Media = iota
	Camera
	Screen // a screencast, as from a portal on Wayland
)

// Stream is a capture stream that is running and fed by a microphone, a
// camera or a screencast.
type Stream struct {
	Media  Media
	Node   uint32 // global id of the stream node
	Source string // description of the node feeding it, when linked

	// SecPID is pipewire.sec.pid: the peer pid PipeWire read from the
	// socket (SO_PEERCRED), so the kernel vouches for it.
	SecPID int
	// Pulse: the client talks PulseAudio, through pipewire-pulse. SecPID is
	// then pipewire-pulse's own pid, and only the self-reported fields
	// below say which application it is.
	Pulse bool

	// Self-reported by the application; they can be anything.
	App        string // application.name
	Binary     string // application.process.binary
	ClaimedPID int    // application.process.id
}

// Claim is who a PulseAudio client says it is.
type Claim struct {
	PID    int
	Binary string
}

// Graph is what Watch reports.
type Graph struct {
	Streams []Stream
	// Claims counts, for each claim a PulseAudio stream in Streams makes,
	// how many PulseAudio clients make it. More clients making a claim than
	// the named process has connections means one of them is lying.
	Claims map[Claim]int
}

// Equal reports whether two graphs report the same thing.
func (g Graph) Equal(o Graph) bool {
	return slices.Equal(g.Streams, o.Streams) && maps.Equal(g.Claims, o.Claims)
}

// ErrClosed is returned when PipeWire closes the connection.
var ErrClosed = errors.New("pipewire: connection closed")

// Logf, when set, receives protocol errors reported by the server.
var Logf func(format string, args ...any)

func logf(format string, args ...any) {
	if Logf != nil {
		Logf(format, args...)
	}
}

// Query connects to the PipeWire socket at path and returns the graph once
// the registry and the bound objects have been read in full.
func Query(ctx context.Context, path string) (Graph, error) {
	var out Graph
	errDone := errors.New("done")
	err := Watch(ctx, path, func(g Graph) error {
		out = g
		return errDone
	})
	if errors.Is(err, errDone) {
		return out, nil
	}
	return Graph{}, err
}

// Watch connects to the PipeWire socket at path and calls fn with the
// graph: first once the initial state is complete, then on every change.
// It returns when ctx ends, the connection fails, or fn returns an error.
func Watch(ctx context.Context, path string, fn func(Graph) error) error {
	c, err := dial(path)
	if err != nil {
		return err
	}
	return run(ctx, c, fn)
}

func run(ctx context.Context, c *conn, fn func(Graph) error) error {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	s := newSession(c)
	if err := s.start(); err != nil {
		return err
	}
	for {
		msgs, err := c.recv()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		for _, m := range msgs {
			if err := s.handle(m); err != nil {
				return err
			}
		}
		if !s.ready {
			continue
		}
		cur := s.graph()
		if !s.reported || !cur.Equal(s.last) {
			s.last, s.reported = cur, true
			if err := fn(cur); err != nil {
				return err
			}
		}
	}
}

type node struct {
	class string
	props map[string]string // global props, then the bound node's props
	state int32
	proxy uint32 // 0 when not bound
}

type client struct {
	props map[string]string
	proxy uint32
}

type link struct{ out, in uint32 }

// session tracks the parts of the PipeWire graph that matter here.
type session struct {
	c *conn

	nodes   map[uint32]*node
	clients map[uint32]*client
	links   map[uint32]link
	proxies map[uint32]uint32 // proxy id -> global id
	free    []uint32          // proxy ids released by the server
	next    uint32

	syncSeq  int32 // the seq of the outstanding sync
	syncs    int   // completed syncs; ready after two
	ready    bool
	last     Graph
	reported bool
}

func newSession(c *conn) *session {
	return &session{
		c:       c,
		nodes:   map[uint32]*node{},
		clients: map[uint32]*client{},
		links:   map[uint32]link{},
		proxies: map[uint32]uint32{},
		next:    firstProxy,
	}
}

// start sends the handshake: hello, a name for this client, the registry
// request and a sync. The first Done means every global has been announced
// (and bind requests sent for the interesting ones); a second sync then
// flushes the Info events of those binds.
func (s *session) start() error {
	var w builder
	w.begin()
	w.Int(versionCore)
	w.end()
	if err := s.c.send(idCore, coreHello, w.b); err != nil {
		return err
	}

	w = builder{}
	w.begin()
	w.Dict("application.name", "camwatch", "application.process.binary", "camwatch")
	w.end()
	if err := s.c.send(idClient, clientUpdateProperties, w.b); err != nil {
		return err
	}

	w = builder{}
	w.begin()
	w.Int(versionRegistry)
	w.Int(idRegistry)
	w.end()
	if err := s.c.send(idCore, coreGetRegistry, w.b); err != nil {
		return err
	}
	return s.sync()
}

func (s *session) sync() error {
	s.syncSeq++
	var w builder
	w.begin()
	w.Int(idCore)
	w.Int(s.syncSeq)
	w.end()
	return s.c.send(idCore, coreSync, w.b)
}

func (s *session) handle(m message) error {
	p := parseStruct(m.body)
	switch m.id {
	case idCore:
		return s.coreEvent(m.opcode, p)
	case idRegistry:
		return s.registryEvent(m.opcode, p)
	}
	gid, ok := s.proxies[m.id]
	if !ok {
		return nil // an object released while the event was in flight
	}
	if n := s.nodes[gid]; n != nil && n.proxy == m.id && m.opcode == nodeEventInfo {
		s.nodeInfo(n, p)
	} else if c := s.clients[gid]; c != nil && c.proxy == m.id && m.opcode == clientEventInfo {
		s.clientInfo(c, p)
	}
	return nil
}

func (s *session) coreEvent(op uint8, p *parser) error {
	switch op {
	case coreEventDone:
		id, seq := p.Int(), p.Int()
		if p.err == nil && id == idCore && seq == s.syncSeq && !s.ready {
			s.syncs++
			if s.syncs == 2 {
				s.ready = true
				return nil
			}
			return s.sync()
		}
	case coreEventPing:
		id, seq := p.Int(), p.Int()
		if p.err != nil {
			return nil
		}
		var w builder
		w.begin()
		w.Int(id)
		w.Int(seq)
		w.end()
		return s.c.send(idCore, corePong, w.b)
	case coreEventError:
		id, seq, res, msg := p.Int(), p.Int(), p.Int(), p.Str()
		logf("pipewire: error on object %d (seq %d): %s (%d)", id, seq, msg, res)
		if id == idCore {
			return fmt.Errorf("pipewire: %s", msg)
		}
	case coreEventRemoveID:
		id := uint32(p.Int())
		if p.err == nil && id >= firstProxy {
			if _, ok := s.proxies[id]; ok {
				delete(s.proxies, id)
				s.free = append(s.free, id)
			}
		}
	}
	return nil
}

func (s *session) registryEvent(op uint8, p *parser) error {
	switch op {
	case registryEventGlobal:
		id := uint32(p.Int())
		p.Int() // permissions
		typ := p.Str()
		version := p.Int()
		props := p.Dict()
		if p.err != nil {
			return nil
		}
		switch typ {
		case typeNode:
			n := &node{class: props["media.class"], props: props}
			s.nodes[id] = n
			if n.class == classAudioCapture || n.class == classVideoCapture {
				proxy, err := s.bind(id, typ, min(version, versionNode))
				if err != nil {
					return err
				}
				n.proxy = proxy
			}
		case typeClient:
			c := &client{props: props}
			s.clients[id] = c
			proxy, err := s.bind(id, typ, min(version, versionClient))
			if err != nil {
				return err
			}
			c.proxy = proxy
		case typeLink:
			out, err1 := strconv.ParseUint(props["link.output.node"], 10, 32)
			in, err2 := strconv.ParseUint(props["link.input.node"], 10, 32)
			if err1 == nil && err2 == nil {
				s.links[id] = link{out: uint32(out), in: uint32(in)}
			}
		}
	case registryEventGlobalRemove:
		id := uint32(p.Int())
		if p.err == nil {
			delete(s.nodes, id)
			delete(s.clients, id)
			delete(s.links, id)
		}
	}
	return nil
}

// bind asks the server for a proxy of global id. Ids are reused only after
// the server has released them (RemoveId), as libpipewire does.
func (s *session) bind(id uint32, typ string, version int32) (uint32, error) {
	var proxy uint32
	if n := len(s.free); n > 0 {
		proxy, s.free = s.free[n-1], s.free[:n-1]
	} else {
		proxy = s.next
		s.next++
	}
	s.proxies[proxy] = id
	var w builder
	w.begin()
	w.Int(int32(id))
	w.String(typ)
	w.Int(version)
	w.Int(int32(proxy))
	w.end()
	return proxy, s.c.send(idRegistry, registryBind, w.b)
}

// nodeInfo applies a Node Info event:
// Struct(Int id, Int max_in, Int max_out, Long change_mask, Int n_in,
// Int n_out, Id state, String error, Dict props, Struct params).
func (s *session) nodeInfo(n *node, p *parser) {
	p.Int()
	p.Int()
	p.Int()
	mask := p.Long()
	p.Int()
	p.Int()
	state := p.Int()
	p.Skip() // error message
	props := p.Dict()
	if p.err != nil {
		return
	}
	if mask&nodeChangeState != 0 {
		n.state = state
	}
	if mask&nodeChangeProps != 0 {
		mergeProps(n.props, props)
	}
}

// clientInfo applies a Client Info event: Struct(Int id, Long mask, Dict props).
func (s *session) clientInfo(c *client, p *parser) {
	p.Int()
	mask := p.Long()
	props := p.Dict()
	if p.err == nil && mask&clientChangeProps != 0 {
		mergeProps(c.props, props)
	}
}

func mergeProps(dst, src map[string]string) {
	for k, v := range src {
		dst[k] = v
	}
}

// graph returns the capture streams that are running and fed by a
// microphone, camera or screencast, ordered by node id, with the claims
// their PulseAudio clients make.
func (s *session) graph() Graph {
	g := Graph{Claims: map[Claim]int{}}
	for id, n := range s.nodes {
		if n.state != stateRunning || (n.class != classAudioCapture && n.class != classVideoCapture) {
			continue
		}
		media, source, ok := s.classify(id, n)
		if !ok {
			continue
		}
		st := Stream{Media: media, Node: id, Source: source}
		if cid, err := strconv.ParseUint(n.props["client.id"], 10, 32); err == nil {
			if c := s.clients[uint32(cid)]; c != nil {
				st.SecPID, _ = strconv.Atoi(c.props["pipewire.sec.pid"])
				st.Pulse = isPulse(c)
				st.ClaimedPID, _ = strconv.Atoi(c.props["application.process.id"])
				st.Binary = c.props["application.process.binary"]
				st.App = c.props["application.name"]
			}
		}
		if st.App == "" {
			st.App = n.props["application.name"]
		}
		if st.Pulse {
			g.Claims[Claim{st.ClaimedPID, st.Binary}] = 0
		}
		g.Streams = append(g.Streams, st)
	}
	slices.SortFunc(g.Streams, func(a, b Stream) int { return cmp.Compare(a.Node, b.Node) })
	for _, c := range s.clients {
		if !isPulse(c) {
			continue
		}
		pid, _ := strconv.Atoi(c.props["application.process.id"])
		claim := Claim{pid, c.props["application.process.binary"]}
		if _, ok := g.Claims[claim]; ok {
			g.Claims[claim]++
		}
	}
	return g
}

func isPulse(c *client) bool { return c.props["client.api"] == "pipewire-pulse" }

// classify says what feeds capture stream id, from the links into it.
//
// A microphone stream counts when a link comes from an audio source; that
// leaves out recordings of a sink monitor or of another application's
// output. A video stream fed by a camera counts as the camera, and one fed
// by any other video source (a screencast portal) as the screen. A running
// stream with no visible links is counted, as the camera or microphone, so
// that nothing is hidden by a graph this client cannot fully see.
func (s *session) classify(id uint32, n *node) (media Media, source string, ok bool) {
	video := n.class == classVideoCapture
	linked, screen := false, ""
	for _, l := range s.links {
		if l.in != id {
			continue
		}
		linked = true
		src := s.nodes[l.out]
		if src == nil {
			continue
		}
		desc := firstNonEmpty(src.props["node.nick"], src.props["node.description"], src.props["node.name"])
		switch {
		case !video && isAudioSource(src.class):
			return Microphone, desc, true
		case video && isCamera(src):
			return Camera, desc, true
		case video && isVideoSource(src.class) && screen == "":
			screen = cmp.Or(desc, "screen")
		}
	}
	switch {
	case screen != "":
		return Screen, screen, true
	case !linked && video:
		return Camera, "", true
	case !linked:
		return Microphone, "", true
	}
	return 0, "", false
}

// isAudioSource reports whether a node of this media class captures from a
// microphone, possibly through a filter such as echo cancellation, which
// shows up as Audio/Source/Virtual.
func isAudioSource(class string) bool {
	return class == "Audio/Source" || strings.HasPrefix(class, "Audio/Source/") || class == "Audio/Duplex"
}

// isVideoSource reports whether a node of this class produces video: a
// device, or a client such as a screencast portal.
func isVideoSource(class string) bool {
	return class == "Video/Source" || strings.HasPrefix(class, "Video/Source/") || class == "Stream/Output/Video"
}

// isCamera reports whether a video source is a camera: a device node (v4l2
// or libcamera), which screencasts never are.
func isCamera(n *node) bool {
	return isVideoSource(n.class) && n.class != "Stream/Output/Video" &&
		(n.props["device.id"] != "" || n.props["media.role"] == "Camera")
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}
