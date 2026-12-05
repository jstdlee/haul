package probe

import (
	"fmt"
	"net"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// pingICMP sends one ICMP echo to host and waits for the reply (or the
// timeout). Uses a privileged raw socket (the container usually runs as
// root); when ICMP is forbidden the caller falls back to pingTCP and
// marks the method accordingly.
func pingICMP(host string, timeout time.Duration) (time.Duration, error) {
	ip, err := resolveV4(host)
	if err != nil {
		return 0, err
	}
	conn, err := icmp.ListenPacket("ip4:icmp", "")
	if err != nil {
		return 0, fmt.Errorf("icmp listen (privileged): %w", err)
	}
	defer conn.Close()

	start := time.Now()
	body := &icmp.Echo{ID: 0x4855, Seq: 1, Data: []byte("haul-probe")}
	msg := icmp.Message{Type: ipv4.ICMPTypeEcho, Code: 0, Body: body}
	wb, err := msg.Marshal(nil)
	if err != nil {
		return 0, err
	}
	conn.SetDeadline(time.Now().Add(timeout))
	var dst net.Addr = &net.IPAddr{IP: ip}
	if _, err := conn.WriteTo(wb, dst); err != nil {
		return 0, fmt.Errorf("icmp write: %w", err)
	}
	rb := make([]byte, 1500)
	for {
		n, _, err := conn.ReadFrom(rb)
		if err != nil {
			return 0, fmt.Errorf("icmp read: %w", err)
		}
		rm, err := icmp.ParseMessage(1 /*IPv4 ICMP*/, rb[:n])
		if err != nil {
			continue // garbage on the wire — keep waiting for our reply
		}
		if rm.Type == ipv4.ICMPTypeEchoReply {
			return time.Since(start), nil
		}
		// non-echo-reply (e.g. destination unreachable) — keep waiting
		// until the deadline.
	}
}

func resolveV4(host string) (net.IP, error) {
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		return ip, nil
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			return v4, nil
		}
	}
	return nil, fmt.Errorf("resolve %s: no IPv4 address", host)
}

// pingTCP is the fallback "ping": a plain TCP connect to host:port.
func pingTCP(host string, port int, timeout time.Duration) (time.Duration, error) {
	start := time.Now()
	conn, err := dial(host, port, timeout)
	if err != nil {
		return 0, err
	}
	conn.Close()
	return time.Since(start), nil
}
