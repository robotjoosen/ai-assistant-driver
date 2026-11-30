package esphome

import (
	"bufio"
	"context"
	"net"
	"os"
	"testing"
	"time"

	"github.com/mycontroller-org/esphome_api/pkg/api"
	"github.com/mycontroller-org/esphome_api/pkg/connection"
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

func TestESPHomeClient_HelloFailsFastWhenTheDeviceDrops(t *testing.T) {
	local, peer := net.Pipe()

	go func() {
		request := make([]byte, 256)
		if _, err := peer.Read(request); err != nil {
			t.Logf("fake device read: %v", err)
		}

		if err := peer.Close(); err != nil {
			t.Logf("fake device close: %v", err)
		}
	}()

	apiConn, err := connection.GetConnection(local, time.Second, "")
	if err != nil {
		t.Fatalf("GetConnection() error = %v", err)
	}

	client := NewESPHomeClient("device:6053")
	client.conn = local
	client.apiConn = apiConn
	client.wg.Add(1)
	go client.readLoop(bufio.NewReader(local))
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Logf("closing client: %v", err)
		}
	})

	done := make(chan error, 1)
	go func() { done <- client.Hello() }()

	select {
	case err := <-done:
		if err == nil {
			t.Error("Hello() succeeded although the device dropped the connection")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Hello() kept waiting after the device dropped the connection")
	}
}

func TestClient_ConnectAfterCloseFails(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Logf("closing listener: %v", err)
		}
	})

	accepted := make(chan struct{}, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}

		accepted <- struct{}{}
		if err := conn.Close(); err != nil {
			t.Logf("closing accepted conn: %v", err)
		}
	}()

	client := NewClient(listener.Addr().String())
	if err := client.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	if err := client.Connect(context.Background()); err == nil {
		t.Error("Connect() after Close() succeeded")
	}

	select {
	case <-accepted:
		t.Error("Connect() after Close() dialled the device")
	default:
	}
}
