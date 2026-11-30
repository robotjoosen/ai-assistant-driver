package esphome

import (
	"bufio"
	"net"
	"os"
	"testing"
	"time"

	"github.com/mycontroller-org/esphome_api/pkg/api"
)

// stalledConn is a connection whose peer stopped reading: every write hits the deadline.
type stalledConn struct {
	net.Conn
}

func (stalledConn) Write([]byte) (int, error) {
	return 0, os.ErrDeadlineExceeded
}

func TestESPHomeClient_FailedWriteDropsTheConnection(t *testing.T) {
	local, peer := net.Pipe()
	t.Cleanup(func() {
		if err := peer.Close(); err != nil {
			t.Logf("closing peer: %v", err)
		}
	})

	client := NewESPHomeClient("device:6053")
	client.conn = stalledConn{Conn: local}
	client.wg.Add(1)
	go client.readLoop(bufio.NewReader(client.conn))
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Logf("closing client: %v", err)
		}
	})

	if err := client.sendWithTypeID(msgPingResponse, &api.PingResponse{}); err == nil {
		t.Fatal("sendWithTypeID() succeeded on a stalled connection")
	}

	select {
	case <-client.ConnectionLost():
	case <-time.After(time.Second):
		t.Fatal("the connection stayed up after a failed write")
	}
}
