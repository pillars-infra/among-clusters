package edgenode

import (
	"context"
	"io"
	"net"
	"sync"

	"github.com/quic-go/quic-go"
)

// pipe copies both ways until both sides finish, one side fails, or ctx ends.
func pipe(ctx context.Context, connection net.Conn, stream *quic.Stream) (toStream, fromStream int64) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		connection.Close()
		stream.CancelRead(0)
		stream.CancelWrite(0)
	})
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		var err error
		if toStream, err = io.Copy(stream, connection); err != nil {
			cancel()
			return
		}
		stream.Close()
	}()
	go func() {
		defer wait.Done()
		var err error
		if fromStream, err = io.Copy(connection, stream); err != nil {
			cancel()
			return
		}
		if tcp, ok := connection.(*net.TCPConn); ok {
			tcp.CloseWrite()
		}
	}()
	wait.Wait()
	// Do not reset a stream that finished cleanly: its last bytes may be in flight.
	stop()
	connection.Close()
	return toStream, fromStream
}
