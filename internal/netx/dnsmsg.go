package netx

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

// Minimal RFC 1035 client: one A query over UDP, no recursion logic, no
// OS cache — so the measured time is the resolver's real response time.

// DNSAnswer is the parsed reply header.
type DNSAnswer struct {
	RTT     time.Duration
	RCode   int // 0 NOERROR, 2 SERVFAIL, 3 NXDOMAIN, 5 REFUSED
	Answers int
}

// buildQuery encodes a recursive A query for name with the given ID.
func buildQuery(id uint16, name string) ([]byte, error) {
	name = strings.TrimSuffix(name, ".")
	if name == "" || len(name) > 253 {
		return nil, fmt.Errorf("invalid DNS name %q", name)
	}
	b := make([]byte, 12, 12+len(name)+6)
	binary.BigEndian.PutUint16(b[0:], id)
	binary.BigEndian.PutUint16(b[2:], 0x0100) // RD
	binary.BigEndian.PutUint16(b[4:], 1)      // QDCOUNT
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 {
			return nil, fmt.Errorf("invalid DNS label in %q", name)
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0, 0, 1, 0, 1) // root, QTYPE A, QCLASS IN
	return b, nil
}

// parseReply validates the header of a reply to query id.
func parseReply(b []byte, id uint16) (DNSAnswer, error) {
	if len(b) < 12 {
		return DNSAnswer{}, errors.New("short DNS reply")
	}
	if binary.BigEndian.Uint16(b[0:]) != id {
		return DNSAnswer{}, errors.New("DNS reply ID mismatch")
	}
	flags := binary.BigEndian.Uint16(b[2:])
	if flags&0x8000 == 0 {
		return DNSAnswer{}, errors.New("DNS packet is not a response")
	}
	return DNSAnswer{RCode: int(flags & 0x000F), Answers: int(binary.BigEndian.Uint16(b[6:]))}, nil
}

type udpDNS struct{}

func (udpDNS) Query(ctx context.Context, server netip.Addr, name string, timeout time.Duration) (DNSAnswer, error) {
	var idb [2]byte
	_, _ = rand.Read(idb[:])
	id := binary.BigEndian.Uint16(idb[:])
	q, err := buildQuery(id, name)
	if err != nil {
		return DNSAnswer{}, err
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "udp", netip.AddrPortFrom(server, 53).String())
	if err != nil {
		return DNSAnswer{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	start := time.Now()
	if _, err := conn.Write(q); err != nil {
		return DNSAnswer{}, err
	}
	buf := make([]byte, 1500)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return DNSAnswer{}, err
		}
		a, perr := parseReply(buf[:n], id)
		if perr != nil {
			continue // stray/spoofed packet: keep waiting until deadline
		}
		a.RTT = time.Since(start)
		return a, nil
	}
}

// randomLabel returns a 16-hex-character cache-busting label.
func randomLabel() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%x", b[:])
}
