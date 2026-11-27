package esphome

import (
	"net"
	"testing"
	"time"
)

func TestNewDialer_EnablesKeepAlive(t *testing.T) {
	d := newDialer()

	if d.Timeout != 10*time.Second {
		t.Errorf("Timeout = %v, want 10s", d.Timeout)
	}

	want := net.KeepAliveConfig{
		Enable:   true,
		Idle:     10 * time.Second,
		Interval: 5 * time.Second,
		Count:    3,
	}
	if d.KeepAliveConfig != want {
		t.Errorf("KeepAliveConfig = %+v, want %+v", d.KeepAliveConfig, want)
	}
}

func TestNewDialer_DialsLocalListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	accepted := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr == nil {
			acceptErr = conn.Close()
		}
		accepted <- acceptErr
	}()

	conn, err := newDialer().Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if err := <-accepted; err != nil {
		t.Errorf("accept: %v", err)
	}
}
