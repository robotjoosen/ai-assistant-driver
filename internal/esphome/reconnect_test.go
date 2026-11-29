package esphome

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mycontroller-org/esphome_api/pkg/api"
	"github.com/mycontroller-org/esphome_api/pkg/connection"
	"google.golang.org/protobuf/proto"
)

const deviceWait = 5 * time.Second

// fakeDevice is an ESPHome native API server on loopback. It answers Hello and hands every
// accepted connection to the test.
type fakeDevice struct {
	listener net.Listener
	conns    chan *deviceConn
	// flaky is how many of the next connections drop the moment the client finishes connecting.
	flaky atomic.Int32
}

type deviceConn struct {
	conn     net.Conn
	api      connection.ApiConnection
	received chan proto.Message
	flaky    bool
}

func newFakeDevice(t *testing.T) *fakeDevice {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	device := &fakeDevice{listener: listener, conns: make(chan *deviceConn, 16)}
	go device.accept()
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Logf("closing fake device listener: %v", err)
		}
	})

	return device
}

func (d *fakeDevice) accept() {
	for {
		conn, err := d.listener.Accept()
		if err != nil {
			return
		}

		apiConn, err := connection.NewPlaintextConnection(conn, deviceWait)
		if err != nil {
			slog.Error("fake device: wrapping connection", "error", err)
			return
		}

		dc := &deviceConn{
			conn:     conn,
			api:      apiConn,
			received: make(chan proto.Message, 1024),
			flaky:    d.flaky.Add(-1) >= 0,
		}
		go dc.serve()
		d.conns <- dc
	}
}

func (dc *deviceConn) serve() {
	defer close(dc.received)

	// The library's reader does not know the voice assistant messages, so parse with ours.
	var parser ESPHomeClient
	reader := bufio.NewReader(dc.conn)
	for {
		msg, err := parser.readRawMessage(reader)
		if err != nil {
			return
		}
		if msg == nil {
			continue
		}

		if _, ok := msg.(*api.HelloRequest); ok {
			if err := dc.api.Write(&api.HelloResponse{ApiVersionMajor: 1, ApiVersionMinor: 9}); err != nil {
				return
			}
			continue
		}

		// SubscribeStates is the last thing Connect sends, so the drop lands just before the
		// client subscribes to the voice assistant.
		if _, ok := msg.(*api.SubscribeStatesRequest); ok && dc.flaky {
			if err := dc.reset(); err != nil {
				slog.Error("fake device: resetting flaky connection", "error", err)
			}
			return
		}

		dc.received <- msg
	}
}

func (d *fakeDevice) next(t *testing.T) *deviceConn {
	t.Helper()

	select {
	case dc := <-d.conns:
		t.Cleanup(func() {
			if err := dc.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				t.Logf("closing fake device connection: %v", err)
			}
		})
		return dc
	case <-time.After(deviceWait):
		t.Fatal("client did not connect to the fake device")
		return nil
	}
}

// waitFor reads what the client sent until a message of the same type as want arrives.
func (dc *deviceConn) waitFor(t *testing.T, want proto.Message) {
	t.Helper()

	deadline := time.After(deviceWait)
	for {
		select {
		case msg, ok := <-dc.received:
			if !ok {
				t.Fatalf("connection closed before %s arrived", proto.MessageName(want))
			}
			if proto.MessageName(msg) == proto.MessageName(want) {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", proto.MessageName(want))
		}
	}
}

// reset drops the connection with a TCP RST, the way a device that reboots disappears.
func (dc *deviceConn) reset() error {
	if tcp, ok := dc.conn.(*net.TCPConn); ok {
		if err := tcp.SetLinger(0); err != nil {
			return fmt.Errorf("setting linger: %w", err)
		}
	}

	if err := dc.conn.Close(); err != nil {
		return fmt.Errorf("closing device connection: %w", err)
	}

	return nil
}

func (dc *deviceConn) mustReset(t *testing.T) {
	t.Helper()

	if err := dc.reset(); err != nil {
		t.Fatal(err)
	}
}

// startSubscribedClient connects a client to device, subscribes it and starts its reconnection
// handler. It returns the client and the device side of the first connection.
func startSubscribedClient(t *testing.T, device *fakeDevice) (*Client, *deviceConn) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	client := NewClient(device.listener.Addr().String(), ReconnectConfig{
		InitialDelay: 10 * time.Millisecond,
		MaxDelay:     50 * time.Millisecond,
		Multiplier:   2,
	})
	t.Cleanup(func() {
		cancel()
		if err := client.Close(); err != nil {
			t.Errorf("close client: %v", err)
		}
	})

	connectErr := make(chan error, 1)
	go func() { connectErr <- client.ConnectWithRetry(ctx) }()

	first := device.next(t)
	if err := <-connectErr; err != nil {
		t.Fatalf("ConnectWithRetry: %v", err)
	}
	if err := client.SubscribeVoiceAssistant(ctx); err != nil {
		t.Fatalf("SubscribeVoiceAssistant: %v", err)
	}
	first.waitFor(t, &api.SubscribeVoiceAssistantRequest{})

	client.StartReconnectionHandler(ctx)

	return client, first
}

func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()

	deadline := time.After(deviceWait)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()

	for !done() {
		select {
		case <-tick.C:
		case <-deadline:
			t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func (c *Client) currentESPHomeClient() *ESPHomeClient {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.esphomeClient
}

func (c *ESPHomeClient) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.closed
}

// The device asks to disconnect, sends a burst of state, and closes the socket. The client must
// reconnect, keep handling messages on the new connection and close the old one.
func TestClient_ReconnectsAfterDeviceDisconnects(t *testing.T) {
	device := newFakeDevice(t)
	client, first := startSubscribedClient(t, device)
	old := client.currentESPHomeClient()

	if err := first.api.Write(&api.DisconnectRequest{}); err != nil {
		t.Fatalf("send DisconnectRequest: %v", err)
	}
	for i := range 200 {
		if err := first.api.Write(&api.SwitchStateResponse{Key: uint32(i)}); err != nil {
			t.Fatalf("send state: %v", err)
		}
	}
	// A graceful close: a reset would make the kernel drop the state still in flight.
	if err := first.conn.Close(); err != nil {
		t.Fatalf("close device connection: %v", err)
	}

	second := device.next(t)
	second.waitFor(t, &api.SubscribeVoiceAssistantRequest{})

	if err := second.api.Write(&api.ListEntitiesMediaPlayerResponse{Key: 77, Name: "speaker"}); err != nil {
		t.Fatalf("send media player entity: %v", err)
	}
	waitUntil(t, "the new connection's messages are handled", func() bool {
		return client.MediaPlayerKey() == 77
	})

	waitUntil(t, "the old connection is closed", old.isClosed)
}

// A connection that drops right after connecting can make the re-subscribe fail. The handler
// must keep going and reconnect again instead of giving up.
func TestClient_KeepsReconnectingWhenResubscribeFails(t *testing.T) {
	device := newFakeDevice(t)
	_, first := startSubscribedClient(t, device)

	const drops = 100
	device.flaky.Store(drops)
	first.mustReset(t)

	for range drops {
		device.next(t)
	}

	device.next(t).waitFor(t, &api.SubscribeVoiceAssistantRequest{})
}

// Back-to-back commands must reach the device in the order they were sent, also after reconnects.
func TestClient_CommandsKeepOrderAcrossReconnects(t *testing.T) {
	device := newFakeDevice(t)
	client, first := startSubscribedClient(t, device)

	first.mustReset(t)

	second := device.next(t)
	second.waitFor(t, &api.SubscribeVoiceAssistantRequest{})
	second.mustReset(t)

	current := device.next(t)
	current.waitFor(t, &api.SubscribeVoiceAssistantRequest{})

	const count = 200
	go func() {
		for i := range count {
			client.Commands() <- Command{Type: CommandSTTEnd, Payload: STTEndPayload{Text: strconv.Itoa(i)}}
		}
	}()

	deadline := time.After(deviceWait)
	for want := 0; want < count; {
		select {
		case msg, ok := <-current.received:
			if !ok {
				t.Fatal("connection closed before all commands arrived")
			}
			event, isEvent := msg.(*api.VoiceAssistantEventResponse)
			if !isEvent || len(event.Data) == 0 {
				continue
			}
			if got := event.Data[0].Value; got != strconv.Itoa(want) {
				t.Fatalf("command %d arrived as %s: commands were reordered", want, got)
			}
			want++
		case <-deadline:
			t.Fatalf("timed out after %d of %d commands", want, count)
		}
	}
}
