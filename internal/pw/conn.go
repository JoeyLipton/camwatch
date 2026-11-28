package pw

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// Wire format of the native protocol (version 3), one message:
//
//	uint32 id         object the message is for (0 = core, 1 = client, ...)
//	uint32 op_size    opcode << 24 | payload size
//	uint32 seq        sender's message counter
//	uint32 n_fds      file descriptors passed with the message
//	payload           a Struct POD, optionally followed by footer PODs
const headerSize = 16

// maxPayload bounds one message: the size field is 24 bits.
const maxPayload = 1<<24 - 1

type message struct {
	id     uint32
	opcode uint8
	seq    uint32
	body   []byte // the payload: a Struct POD plus any footers
}

// conn frames messages over the PipeWire socket.
type conn struct {
	c    *net.UnixConn
	seq  uint32
	rbuf []byte
	oob  []byte
}

// SocketPath returns the path of the PipeWire socket the way libpipewire
// resolves it: $PIPEWIRE_REMOTE (absolute, or relative to the runtime dir)
// in $PIPEWIRE_RUNTIME_DIR, $XDG_RUNTIME_DIR or /run/user/<uid>.
func SocketPath() string {
	name := os.Getenv("PIPEWIRE_REMOTE")
	if name == "" {
		name = "pipewire-0"
	}
	if filepath.IsAbs(name) {
		return name
	}
	dir := os.Getenv("PIPEWIRE_RUNTIME_DIR")
	if dir == "" {
		dir = runtimeDir()
	}
	return filepath.Join(dir, name)
}

// PulseSocketPath returns the path PulseAudio clients connect to, which
// pipewire-pulse serves: $PULSE_RUNTIME_PATH/native, or pulse/native in the
// runtime dir.
func PulseSocketPath() string {
	if dir := os.Getenv("PULSE_RUNTIME_PATH"); dir != "" {
		return filepath.Join(dir, "native")
	}
	return filepath.Join(runtimeDir(), "pulse", "native")
}

func runtimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return dir
	}
	return "/run/user/" + strconv.Itoa(os.Getuid())
}

func dial(path string) (*conn, error) {
	c, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	return newConn(c), nil
}

func newConn(c *net.UnixConn) *conn {
	return &conn{c: c, oob: make([]byte, syscall.CmsgSpace(4*32))}
}

func (c *conn) Close() error { return c.c.Close() }

// send writes one message whose payload is pod.
func (c *conn) send(id uint32, opcode uint8, pod []byte) error {
	if len(pod) > maxPayload {
		return fmt.Errorf("pipewire: message too large (%d bytes)", len(pod))
	}
	b := make([]byte, 0, headerSize+len(pod))
	b = le.AppendUint32(b, id)
	b = le.AppendUint32(b, uint32(opcode)<<24|uint32(len(pod)))
	b = le.AppendUint32(b, c.seq)
	b = le.AppendUint32(b, 0)
	b = append(b, pod...)
	c.seq++
	_, err := c.c.Write(b)
	return closedErr(err)
}

// closedErr maps the ways a peer can go away to ErrClosed: EOF, or a reset
// when it exits with unread data.
func closedErr(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return ErrClosed
	}
	return err
}

// recv blocks for one read and returns every complete message received so
// far, in order. Partial messages stay buffered for the next call. File
// descriptors the server passes (shared memory for AddMem) are closed at
// once: nothing here maps memory.
func (c *conn) recv() ([]message, error) {
	var buf [32 << 10]byte
	n, oobn, _, _, err := c.c.ReadMsgUnix(buf[:], c.oob)
	closeFds(c.oob[:oobn])
	if n == 0 && err == nil {
		return nil, ErrClosed // a zero-byte read on a stream socket is EOF
	}
	if err != nil {
		return nil, closedErr(err)
	}
	c.rbuf = append(c.rbuf, buf[:n]...)

	var msgs []message
	for len(c.rbuf) >= headerSize {
		opSize := le.Uint32(c.rbuf[4:])
		size := int(opSize & maxPayload)
		if len(c.rbuf) < headerSize+size {
			break
		}
		body := make([]byte, size)
		copy(body, c.rbuf[headerSize:headerSize+size])
		msgs = append(msgs, message{
			id:     le.Uint32(c.rbuf),
			opcode: uint8(opSize >> 24),
			seq:    le.Uint32(c.rbuf[8:]),
			body:   body,
		})
		c.rbuf = c.rbuf[headerSize+size:]
	}
	// Reclaim the buffer once it is drained so it does not grow forever.
	if len(c.rbuf) == 0 {
		c.rbuf = c.rbuf[:0:0]
	}
	return msgs, nil
}

func closeFds(oob []byte) {
	if len(oob) == 0 {
		return
	}
	cmsgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return
	}
	for _, m := range cmsgs {
		fds, err := syscall.ParseUnixRights(&m)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			syscall.Close(fd)
		}
	}
}
