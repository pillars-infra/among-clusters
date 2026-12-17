package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/re8ch/among-clusters/internal/model"
)

// Each stream carries exactly one request and one reply, delimited by FIN.
// The extra byte detects truncation without relaying partial datagrams.
const maxDatagram = 65507
const datagramTimeout = 3 * time.Second

func serveDatagrams(ctx context.Context, listener net.PacketConn, registry *sessionRegistry, route importRoute) {
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	defer listener.Close()
	id := model.UDPRoutePrefix + route.ServiceIdentity
	if len(id) > 2048 {
		return
	}
	slots := make(chan struct{}, 32)
	buf := make([]byte, maxDatagram+1)
	for {
		n, source, err := listener.ReadFrom(buf)
		if err != nil {
			return
		}
		conn := registry.get(route.ExpectedSPIFFEID)
		if conn == nil || n == 0 || n > maxDatagram {
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			continue
		}
		go func(payload []byte, addr net.Addr) {
			defer func() { <-slots }()
			stream, err := conn.OpenStream()
			if err != nil {
				return
			}
			defer stream.CancelRead(0)
			stream.SetDeadline(time.Now().Add(datagramTimeout))
			header := binary.BigEndian.AppendUint16(nil, uint16(len(id)))
			if _, err := stream.Write(append(header, id...)); err != nil {
				stream.CancelWrite(1)
				return
			}
			if _, err := stream.Write(payload); err != nil {
				stream.CancelWrite(1)
				return
			}
			if err := stream.Close(); err != nil {
				return
			}
			reply, err := io.ReadAll(io.LimitReader(stream, maxDatagram+1))
			if err == nil && len(reply) > 0 && len(reply) <= maxDatagram {
				listener.WriteTo(reply, addr)
			}
		}(append([]byte(nil), buf[:n]...), source)
	}
}

func replyDatagram(stream *quic.Stream, route exportRoute, stillAllowed func() bool) {
	defer stream.CancelRead(0)
	expires, err := time.Parse(time.RFC3339Nano, route.ExpiresAt)
	if err != nil {
		return
	}
	deadline := time.Now().Add(datagramTimeout)
	if expires.Before(deadline) {
		deadline = expires
	}
	stream.SetDeadline(deadline)
	request, err := io.ReadAll(io.LimitReader(stream, maxDatagram+1))
	if err != nil || len(request) == 0 || len(request) > maxDatagram {
		return
	}
	target, err := netip.ParseAddrPort(route.UDPTarget)
	if err != nil || !target.Addr().IsValid() || !stillAllowed() || !time.Now().Before(deadline) {
		return
	}
	upstream, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(target))
	if err != nil {
		return
	}
	defer upstream.Close()
	upstream.SetDeadline(deadline)
	if _, err := upstream.Write(request); err != nil {
		return
	}
	buf := make([]byte, maxDatagram+1)
	n, err := upstream.Read(buf)
	if err == nil && n > 0 && n <= maxDatagram && stillAllowed() {
		stream.Write(buf[:n])
	}
}
