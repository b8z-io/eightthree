package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The NTG6 head unit in this EQC is a DHCP client on its USB network interface: it sends
// DHCPDISCOVER from 0.0.0.0:68 and does not answer ARP until it has an IPv4 address.
// The toolkit's Pi normally runs dnsmasq; this is the equivalent minimal DHCP responder.
// It hands the head unit 192.168.42.1/24 and ignores the phone's own DHCP client on usb0.

const (
	dhcpHUIP   = "192.168.42.1"
	dhcpMask   = "255.255.255.0"
	dhcpServer = "192.168.42.50"
)

type DHCPServer struct {
	d      *Daemon
	conn   *net.UDPConn
	stop   chan struct{}
	once   sync.Once
	ownMAC string
	seen   int
}

func (d *Daemon) startDHCPServer() {
	if d.dhcpServer != nil {
		return
	}
	own := strings.ToLower(readTrim("/sys/class/net/usb0/address"))
	lc := net.ListenConfig{
		Control: func(network, address string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) {
				// Bind the socket to usb0: a socket bound to 0.0.0.0 would send the broadcast
				// reply out wlan0 (the default route), and the head unit would never see it.
				serr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, "usb0")
				if serr == nil {
					serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1)
				}
				if serr == nil {
					serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
				}
			}); err != nil {
				return err
			}
			return serr
		},
	}
	pc, err := lc.ListenPacket(context.Background(), "udp4", "0.0.0.0:67")
	if err != nil {
		d.logf("DHCP responder could not bind :67: %v", err)
		return
	}
	conn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return
	}
	s := &DHCPServer{d: d, conn: conn, stop: make(chan struct{}), ownMAC: own}
	d.mu.Lock()
	d.dhcpServer = s
	d.mu.Unlock()
	d.logf("DHCP responder listening on usb0 (:67) — head unit will be offered %s/24", dhcpHUIP)
	go s.loop()
}

func (s *DHCPServer) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		close(s.stop)
		_ = s.conn.Close()
	})
}

func (s *DHCPServer) loop() {
	buf := make([]byte, 1500)
	for {
		_ = s.conn.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.stop:
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n < 240 {
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		s.handle(pkt)
	}
}

type dhcpParsed struct {
	msgType byte
	xid     uint32
	flags   uint16
	chaddr  [6]byte
	reqIP   net.IP
	host    string
}

func parseDHCP(p []byte) (dhcpParsed, bool) {
	var out dhcpParsed
	if len(p) < 240 || p[0] != 1 || p[1] != 1 || p[2] != 6 {
		return out, false
	}
	if p[236] != 0x63 || p[237] != 0x82 || p[238] != 0x53 || p[239] != 0x63 {
		return out, false
	}
	out.xid = binary.BigEndian.Uint32(p[4:8])
	out.flags = binary.BigEndian.Uint16(p[10:12])
	copy(out.chaddr[:], p[28:34])
	for o := 240; o < len(p); {
		code := p[o]
		o++
		if code == 0 {
			continue
		}
		if code == 255 {
			break
		}
		if o >= len(p) {
			break
		}
		l := int(p[o])
		o++
		if o+l > len(p) {
			break
		}
		v := p[o : o+l]
		o += l
		switch code {
		case 53:
			if l >= 1 {
				out.msgType = v[0]
			}
		case 50:
			if l == 4 {
				out.reqIP = net.IPv4(v[0], v[1], v[2], v[3])
			}
		case 12:
			out.host = string(v)
		}
	}
	return out, out.msgType != 0
}

func macString(b [6]byte) string {
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

func dhcpReply(req []byte, msgType byte, yiaddr net.IP) []byte {
	out := make([]byte, 300)
	copy(out[0:236], req[0:236])
	out[0] = 2 // BOOTREPLY
	out[10], out[11] = 0, 0
	// ciaddr, yiaddr, siaddr, giaddr
	for i := 12; i < 24; i++ {
		out[i] = 0
	}
	if yiaddr != nil {
		copy(out[16:20], yiaddr.To4())
	}
	for i := 24; i < 28; i++ { // giaddr stays zero: no relay
		out[i] = 0
	}
	out[236], out[237], out[238], out[239] = 0x63, 0x82, 0x53, 0x63
	o := 240
	add := func(code byte, val ...byte) {
		out[o] = code
		out[o+1] = byte(len(val))
		copy(out[o+2:], val)
		o += 2 + len(val)
	}
	add(53, msgType)
	ip4 := net.ParseIP(dhcpServer).To4()
	add(54, ip4...)
	if msgType != 6 { // not NAK
		add(51, 0, 0, 0x51, 0x80) // 86400s lease
		add(1, net.ParseIP(dhcpMask).To4()...)
		add(3, ip4...)            // router = phone
		add(6, ip4...)            // DNS = phone
		add(58, 0, 0, 0xA8, 0xC0) // T1 43200
		add(59, 0, 0, 0xE1, 0x00) // T2 75600
	}
	out[o] = 255
	o++
	return out[:o]
}

func (s *DHCPServer) handle(req []byte) {
	p, ok := parseDHCP(req)
	if !ok {
		return
	}
	from := macString(p.chaddr)
	if from == s.ownMAC {
		return // our own Android DHCP client on usb0
	}
	offer := net.ParseIP(dhcpHUIP).To4()
	var reply []byte
	label := ""
	switch p.msgType {
	case 1: // DISCOVER
		reply = dhcpReply(req, 2, offer)
		label = "OFFER"
	case 3: // REQUEST
		if p.reqIP != nil && !p.reqIP.Equal(offer) {
			reply = dhcpReply(req, 6, nil)
			label = "NAK"
		} else {
			reply = dhcpReply(req, 5, offer)
			label = "ACK"
		}
	case 8: // INFORM
		reply = dhcpReply(req, 5, nil)
		label = "ACK(INFORM)"
	default:
		return
	}
	if _, err := s.conn.WriteToUDP(reply, &net.UDPAddr{IP: net.IPv4bcast, Port: 68}); err != nil {
		if s.seen < 4 {
			s.d.logf("DHCP reply to %s failed: %v", from, err)
			s.seen++
		}
		return
	}
	if s.seen < 10 {
		reqIP := "-"
		if p.reqIP != nil {
			reqIP = p.reqIP.String()
		}
		s.d.logf("DHCP %s → %s (%s, requested %s, host %q)", label, from, dhcpHUIP, reqIP, p.host)
		s.seen++
	}
}
