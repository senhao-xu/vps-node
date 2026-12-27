package probe

import (
	"bytes"
	"context"
	"crypto/rand"
	"net"
	"os"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// LostIPv4 returns the number of lost replies out of five probes, or nil
// if the socket or route is unavailable.
func LostIPv4(ctx context.Context, ip net.IP) *int {
	var target net.Addr = &net.UDPAddr{IP: ip}
	conn, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil {
		target = &net.IPAddr{IP: ip}
		conn, err = icmp.ListenPacket("ip4:icmp", "0.0.0.0")
		if err != nil {
			return nil
		}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	payload := []byte(rand.Text())
	buffer := make([]byte, 1500)
	lost := 0
	for seq := range 5 {
		message := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: os.Getpid() & 0xffff, Seq: seq, Data: payload}}
		packet, err := message.Marshal(nil)
		if err != nil || conn.SetDeadline(time.Now().Add(time.Second)) != nil {
			return nil
		}
		if _, err := conn.WriteTo(packet, target); err != nil {
			return nil
		}
		for {
			n, peer, err := conn.ReadFrom(buffer)
			if os.IsTimeout(err) {
				lost++
				break
			}
			if err != nil {
				return nil
			}
			reply, err := icmp.ParseMessage(1, buffer[:n])
			if err != nil || reply.Type != ipv4.ICMPTypeEchoReply {
				continue
			}
			var source net.IP
			switch addr := peer.(type) {
			case *net.UDPAddr:
				source = addr.IP
			case *net.IPAddr:
				source = addr.IP
			}
			if !source.Equal(ip) {
				continue
			}
			echo, ok := reply.Body.(*icmp.Echo)
			if ok && echo.Seq == seq && bytes.Equal(echo.Data, payload) {
				break
			}
		}
	}
	return &lost
}
