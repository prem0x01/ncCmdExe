package core

import (
	"fmt"
	"net"
	"sync/atomic"
)

// udpPeer is a UDP listener's conversation with one sender: it reads only that
// sender's datagrams and writes replies to it. Datagrams from anyone else are
// dropped, so what is typed here never reaches a stranger who happens to send
// something later.
type udpPeer struct {
	net.PacketConn
	peer   net.Addr
	first  []byte // the datagram that started the conversation, not yet read
	warned atomic.Bool
}

// acceptUDP waits for the first datagram on pc.
func acceptUDP(pc net.PacketConn) (*udpPeer, error) {
	buf := make([]byte, 64*1024)
	n, from, err := pc.ReadFrom(buf)
	if err != nil {
		return nil, err
	}
	return &udpPeer{PacketConn: pc, peer: from, first: buf[:n]}, nil
}

func (u *udpPeer) RemoteAddr() net.Addr { return u.peer }

func (u *udpPeer) Write(b []byte) (int, error) { return u.WriteTo(b, u.peer) }

func (u *udpPeer) Read(b []byte) (int, error) {
	if u.first != nil {
		n := copy(b, u.first)
		u.first = nil
		return n, nil
	}
	for {
		n, from, err := u.ReadFrom(b)
		if err != nil {
			return 0, err
		}
		if from.String() == u.peer.String() {
			return n, nil
		}
		// Said once: a flood of strangers must not flood the screen.
		if !u.warned.Swap(true) {
			status(srvWarn.Render(fmt.Sprintf("✗ ignoring %s: already talking to %s (--keep-open receives from everyone)", from, u.peer)))
		}
	}
}
