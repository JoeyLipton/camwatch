package proc

import (
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"syscall"
)

// sock_diag for AF_UNIX (linux/sock_diag.h, linux/unix_diag.h). It lists the
// unix sockets of this network namespace with their bound name and the
// inode of their peer, and needs no privileges.
const (
	netlinkSockDiag  = 4  // NETLINK_SOCK_DIAG
	sockDiagByFamily = 20 // SOCK_DIAG_BY_FAMILY

	udiagShowName = 0x1
	udiagShowPeer = 0x4

	unixDiagName = 0
	unixDiagPeer = 2

	unixDiagReqLen = 24
	unixDiagMsgLen = 16
)

// UnixPeers returns the inodes of the sockets connected to the unix socket
// bound at path: the client ends of every connection its server accepted.
// A server's accepted sockets carry the listener's name, so they are found
// by name; the kernel reports each one's peer.
func UnixPeers(path string) (map[uint64]bool, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, netlinkSockDiag)
	if err != nil {
		return nil, os.NewSyscallError("socket", err)
	}
	defer syscall.Close(fd)
	if err := syscall.Sendto(fd, unixDiagRequest(), 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		return nil, os.NewSyscallError("sendto", err)
	}

	peers := map[uint64]bool{}
	buf := make([]byte, 64<<10)
	for {
		n, _, err := syscall.Recvfrom(fd, buf, 0)
		if err != nil {
			return nil, os.NewSyscallError("recvfrom", err)
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return nil, err
		}
		for _, m := range msgs {
			switch m.Header.Type {
			case syscall.NLMSG_DONE:
				return peers, nil
			case syscall.NLMSG_ERROR:
				if len(m.Data) >= 4 {
					if errno := int32(binary.NativeEndian.Uint32(m.Data)); errno != 0 {
						return nil, os.NewSyscallError("sock_diag", syscall.Errno(-errno))
					}
				}
				return nil, errors.New("sock_diag: error")
			}
			if name, peer, ok := parseUnixDiag(m.Data); ok && name == path && peer != 0 {
				peers[uint64(peer)] = true
			}
		}
	}
}

func unixDiagRequest() []byte {
	b := make([]byte, syscall.NLMSG_HDRLEN+unixDiagReqLen)
	ne := binary.NativeEndian
	ne.PutUint32(b[0:], uint32(len(b)))
	ne.PutUint16(b[4:], sockDiagByFamily)
	ne.PutUint16(b[6:], syscall.NLM_F_REQUEST|syscall.NLM_F_DUMP)
	ne.PutUint32(b[8:], 1) // seq
	r := b[syscall.NLMSG_HDRLEN:]
	r[0] = syscall.AF_UNIX
	ne.PutUint32(r[4:], ^uint32(0)) // every state
	ne.PutUint32(r[12:], udiagShowName|udiagShowPeer)
	ne.PutUint32(r[16:], ^uint32(0)) // no cookie
	ne.PutUint32(r[20:], ^uint32(0))
	return b
}

// parseUnixDiag reads a unix_diag_msg and its name and peer attributes.
func parseUnixDiag(b []byte) (name string, peer uint32, ok bool) {
	if len(b) < unixDiagMsgLen {
		return "", 0, false
	}
	ne := binary.NativeEndian
	for a := b[unixDiagMsgLen:]; len(a) >= 4; {
		l := int(ne.Uint16(a))
		if l < 4 || l > len(a) {
			break
		}
		typ, v := ne.Uint16(a[2:]), a[4:l]
		switch {
		case typ == unixDiagName:
			// The kernel includes the C string's terminating NUL.
			name = strings.TrimRight(string(v), "\x00")
		case typ == unixDiagPeer && len(v) >= 4:
			peer = ne.Uint32(v)
		}
		a = a[min((l+3)&^3, len(a)):]
	}
	return name, peer, true
}
