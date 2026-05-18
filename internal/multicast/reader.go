package multicast

import (
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
)

const ipMulticastAll = 49

var ErrReadTimeout = errors.New("multicast read timeout")

// Reader reads MPEG-TS packets from a UDP multicast group.
type Reader struct {
	conn *net.UDPConn
	addr *net.UDPAddr
	buf  []byte
}

// NewReader creates a new multicast reader for the given group address, port, and interface.
func NewReader(multicastAddr string, port int, ifaceName string, bufferSize int) (*Reader, error) {
	addr, err := net.ResolveUDPAddr("udp", fmt.Sprintf("%s:%d", multicastAddr, port))
	if err != nil {
		return nil, fmt.Errorf("resolve udp addr: %w", err)
	}

	var iface *net.Interface
	if ifaceName != "" {
		iface, err = net.InterfaceByName(ifaceName)
		if err != nil {
			return nil, fmt.Errorf("find interface %q: %w", ifaceName, err)
		}
	}

	conn, err := net.ListenMulticastUDP("udp", iface, addr)
	if err != nil {
		return nil, fmt.Errorf("listen multicast: %w", err)
	}

	// Set socket receive buffer
	rawConn, err := conn.SyscallConn()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("get syscall conn: %w", err)
	}
	rawConn.Control(func(fd uintptr) {
		syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, bufferSize)
		syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, ipMulticastAll, 0)
	})

	return &Reader{
		conn: conn,
		addr: addr,
		buf:  make([]byte, 64*1024),
	}, nil
}

// ReadPacket reads one UDP datagram payload from the multicast socket.
func (r *Reader) ReadPacket() ([]byte, error) {
	n, _, err := r.conn.ReadFromUDP(r.buf)
	if err != nil {
		return nil, fmt.Errorf("read udp: %w", err)
	}
	// Return a copy so the caller owns the data
	data := make([]byte, n)
	copy(data, r.buf[:n])
	return data, nil
}

// ReadPacketTimeout reads one UDP datagram payload with a read timeout.
func (r *Reader) ReadPacketTimeout(timeout time.Duration) ([]byte, error) {
	if err := r.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, fmt.Errorf("set read deadline: %w", err)
	}
	data, err := r.ReadPacket()
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return nil, ErrReadTimeout
		}
		return nil, err
	}
	return data, nil
}

// Close closes the multicast socket.
func (r *Reader) Close() error {
	return r.conn.Close()
}

// Addr returns the multicast address.
func (r *Reader) Addr() *net.UDPAddr {
	return r.addr
}
