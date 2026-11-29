package esphome

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/mycontroller-org/esphome_api/pkg/api"
	"github.com/mycontroller-org/esphome_api/pkg/connection"
	"google.golang.org/protobuf/proto"
)

const (
	msgHelloRequest           = 1
	msgHelloResponse          = 2
	msgConnectRequest         = 3
	msgConnectResponse        = 4
	msgDisconnectRequest      = 5
	msgDisconnectResponse     = 6
	msgPingRequest            = 7
	msgPingResponse           = 8
	msgDeviceInfoRequest      = 9
	msgDeviceInfoResponse     = 10
	msgListEntitiesRequest    = 11
	msgListEntitiesResponse   = 19
	msgSubscribeStatesRequest = 20
	msgSubscribeLogsRequest   = 28

	msgBinarySensorStateResponse        = 21
	msgListEntitiesBinarySensorResponse = 12
	msgLightStateResponse               = 24
	msgSwitchStateResponse              = 26
	msgSelectStateResponse              = 53
	msgListEntitiesLightResponse        = 15
	msgLightCommandRequest              = 32
	msgListEntitiesMediaPlayerResponse  = 63
	msgMediaPlayerStateResponse         = 64
	msgMediaPlayerCommandRequest        = 65

	msgSubscribeVoiceAssistant = 89
	msgVoiceAssistantRequest   = 90
	msgVoiceAssistantResponse  = 91
	msgVoiceAssistantEvent     = 92
	msgVoiceAssistantAudio     = 106
)

// maxFrameLength caps one plaintext frame. The largest real message, a voice audio chunk, is a
// few kB; a larger length comes from a broken or hostile peer and must not drive an allocation.
const maxFrameLength = 1 << 20

var (
	errInvalidPreamble = errors.New("invalid frame preamble, want 0x00 (plaintext)")
	errFrameTooLarge   = errors.New("frame length over limit")
)

type pendingRequest struct {
	responseTypeID uint64
	responseChan   chan proto.Message
}

type ESPHomeClient struct {
	mu           sync.Mutex
	address      string
	clientID     string
	closed       bool
	wg           sync.WaitGroup
	msgChan      chan proto.Message
	stopChan     chan struct{}
	disconnected chan struct{}
	conn         net.Conn
	apiConn      connection.ApiConnection

	pendingMu   sync.Mutex
	pendingReqs map[uint64]*pendingRequest
}

func NewESPHomeClient(address string) *ESPHomeClient {
	return &ESPHomeClient{
		address: address,
		// Sized for the entity list the device sends right after connecting, before the handler
		// catches up; at 10 the daemon dropped about 5 entity messages on every connect.
		msgChan:      make(chan proto.Message, 256),
		stopChan:     make(chan struct{}),
		disconnected: make(chan struct{}, 1),
		pendingReqs:  make(map[uint64]*pendingRequest),
	}
}

// newDialer enables TCP keepalive so a device that vanishes without closing is noticed.
func newDialer() *net.Dialer {
	return &net.Dialer{
		Timeout: 10 * time.Second,
		KeepAliveConfig: net.KeepAliveConfig{
			Enable:   true,
			Idle:     10 * time.Second,
			Interval: 5 * time.Second,
			Count:    3,
		},
	}
}

func (c *ESPHomeClient) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.apiConn != nil {
		return nil
	}

	conn, err := newDialer().Dial("tcp", c.address)
	if err != nil {
		slog.Error("failed to dial ESPHome device", "error", err)
		return err
	}

	c.conn = conn

	apiConn, err := connection.GetConnection(conn, 10*time.Second, "")
	if err != nil {
		slog.Error("failed to create API connection", "error", err)
		conn.Close()
		return err
	}

	c.apiConn = apiConn

	if err := apiConn.Handshake(); err != nil {
		slog.Error("handshake failed", "error", err)
		conn.Close()
		return err
	}

	c.wg.Add(1)
	go c.readLoop(bufio.NewReader(conn))

	return nil
}

func (c *ESPHomeClient) readLoop(reader *bufio.Reader) {
	defer c.wg.Done()

	for {
		select {
		case <-c.stopChan:
			return
		default:
			msg, err := c.readRawMessage(reader)
			if err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					slog.Info("connection closed")
				} else {
					slog.Error("read error", "error", err)
				}
				select {
				case c.disconnected <- struct{}{}:
				default:
				}
				return
			}
			c.routeMessage(msg)
		}
	}
}

func (c *ESPHomeClient) readRawMessage(reader *bufio.Reader) (proto.Message, error) {
	preamble, err := reader.ReadByte()
	if err != nil {
		return nil, err
	}

	if preamble != 0x00 {
		return nil, fmt.Errorf("%w: got %#x", errInvalidPreamble, preamble)
	}

	length, err := readUvarint(reader)
	if err != nil {
		return nil, err
	}

	if length > maxFrameLength {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", errFrameTooLarge, length, maxFrameLength)
	}

	typeID, err := readUvarint(reader)
	if err != nil {
		return nil, err
	}

	data := make([]byte, length)
	if _, err := io.ReadFull(reader, data); err != nil {
		return nil, err
	}

	slog.Debug("received raw message", "typeID", typeID, "length", length)

	msg := getMessageForTypeID(typeID)
	if msg == nil {
		slog.Warn("unknown message type", "typeID", typeID)
		return nil, nil
	}

	if err := proto.Unmarshal(data, msg); err != nil {
		slog.Error("failed to unmarshal message", "typeID", typeID, "error", err)
		return nil, err
	}

	return msg, nil
}

func readUvarint(reader *bufio.Reader) (uint64, error) {
	var x uint64
	var s uint
	for i := 0; ; i++ {
		b, err := reader.ReadByte()
		if err != nil {
			return 0, err
		}
		if b < 0x80 {
			return x | uint64(b)<<s, nil
		}
		x |= uint64(b&0x7f) << s
		s += 7
		if i > 10 {
			return 0, errors.New("varint too long")
		}
	}
}

func getMessageForTypeID(typeID uint64) proto.Message {
	switch typeID {
	case msgHelloRequest:
		return &api.HelloRequest{}
	case msgHelloResponse:
		return &api.HelloResponse{}
	case msgConnectRequest:
		return &api.ConnectRequest{}
	case msgConnectResponse:
		return &api.ConnectResponse{}
	case msgDisconnectRequest:
		return &api.DisconnectRequest{}
	case msgDisconnectResponse:
		return &api.DisconnectResponse{}
	case msgPingRequest:
		return &api.PingRequest{}
	case msgPingResponse:
		return &api.PingResponse{}
	case msgDeviceInfoRequest:
		return &api.DeviceInfoRequest{}
	case msgDeviceInfoResponse:
		return &api.DeviceInfoResponse{}
	case msgListEntitiesRequest:
		return &api.ListEntitiesRequest{}
	case msgListEntitiesResponse:
		return &api.ListEntitiesDoneResponse{}
	case msgSubscribeStatesRequest:
		return &api.SubscribeStatesRequest{}
	case msgSubscribeLogsRequest:
		return &api.SubscribeLogsRequest{}
	case msgListEntitiesBinarySensorResponse:
		return &api.ListEntitiesBinarySensorResponse{}
	case msgBinarySensorStateResponse:
		return &api.BinarySensorStateResponse{}
	case msgLightStateResponse:
		return &api.LightStateResponse{}
	case msgSwitchStateResponse:
		return &api.SwitchStateResponse{}
	case msgSelectStateResponse:
		return &api.SelectStateResponse{}
	case msgListEntitiesLightResponse:
		return &api.ListEntitiesLightResponse{}
	case msgListEntitiesMediaPlayerResponse:
		return &api.ListEntitiesMediaPlayerResponse{}
	case msgMediaPlayerStateResponse:
		return &api.MediaPlayerStateResponse{}
	case msgMediaPlayerCommandRequest:
		return &api.MediaPlayerCommandRequest{}
	case msgSubscribeVoiceAssistant:
		return &api.SubscribeVoiceAssistantRequest{}
	case msgVoiceAssistantRequest:
		return &api.VoiceAssistantRequest{}
	case msgVoiceAssistantResponse:
		return &api.VoiceAssistantResponse{}
	case msgVoiceAssistantEvent:
		return &api.VoiceAssistantEventResponse{}
	case msgVoiceAssistantAudio:
		return &api.VoiceAssistantAudio{}
	default:
		return nil
	}
}

func (c *ESPHomeClient) routeMessage(msg proto.Message) {
	if msg == nil {
		return
	}

	msgTypeID := api.TypeID(msg)
	slog.Debug("received message", "type", proto.MessageName(msg), "typeID", msgTypeID)

	if _, ok := msg.(*api.PingRequest); ok {
		c.sendWithTypeID(msgPingResponse, &api.PingResponse{})
		return
	}

	c.pendingMu.Lock()
	req, found := c.pendingReqs[msgTypeID]
	c.pendingMu.Unlock()

	if found {
		select {
		case req.responseChan <- msg:
		default:
			slog.Warn("response channel full, dropping")
		}
		return
	}

	select {
	case c.msgChan <- msg:
	case <-c.stopChan:
	default:
		slog.Warn("message channel full, dropping")
	}
}

func (c *ESPHomeClient) SubscribeStates() error {
	slog.Debug("→ SubscribeStates")

	if err := c.apiConn.Write(&api.SubscribeStatesRequest{}); err != nil {
		slog.Error("SubscribeStates failed", "error", err)
		return err
	}

	slog.Debug("SubscribeStates sent")
	return nil
}

func (c *ESPHomeClient) ListEntities() error {
	slog.Debug("→ ListEntities")

	if err := c.apiConn.Write(&api.ListEntitiesRequest{}); err != nil {
		slog.Error("ListEntities failed", "error", err)
		return err
	}

	slog.Debug("ListEntities sent")
	return nil
}

func (c *ESPHomeClient) Hello() error {
	slog.Debug("→ Hello")

	_, err := c.sendAndWaitForResponse(&api.HelloRequest{
		ClientInfo: c.clientID,
	}, msgHelloResponse)
	if err != nil {
		slog.Error("Hello failed", "error", err)
		return err
	}

	slog.Info("Hello successful")
	return nil
}

func (c *ESPHomeClient) Login(password string) error {
	slog.Debug("→ Connect (login)")

	_, err := c.sendAndWaitForResponse(&api.ConnectRequest{
		Password: password,
	}, msgConnectResponse)
	if err != nil {
		slog.Warn("Login failed (continuing anyway)", "error", err)
		return err
	}

	slog.Info("Login successful")
	return nil
}

func (c *ESPHomeClient) sendAndWaitForResponse(msg proto.Message, responseTypeID uint64) (proto.Message, error) {
	slog.Debug("→ sending message (waiting)", "type", proto.MessageName(msg), "responseTypeID", responseTypeID)

	responseChan := make(chan proto.Message, 1)

	// Register before writing: a fast reply would otherwise miss the waiter and cost a 10 s timeout.
	c.pendingMu.Lock()
	c.pendingReqs[responseTypeID] = &pendingRequest{
		responseTypeID: responseTypeID,
		responseChan:   responseChan,
	}
	c.pendingMu.Unlock()

	if err := c.apiConn.Write(msg); err != nil {
		c.pendingMu.Lock()
		delete(c.pendingReqs, responseTypeID)
		c.pendingMu.Unlock()
		slog.Error("write failed", "type", proto.MessageName(msg), "error", err)
		return nil, err
	}

	select {
	case resp := <-responseChan:
		c.pendingMu.Lock()
		delete(c.pendingReqs, responseTypeID)
		c.pendingMu.Unlock()
		return resp, nil
	case <-time.After(10 * time.Second):
		c.pendingMu.Lock()
		delete(c.pendingReqs, responseTypeID)
		c.pendingMu.Unlock()
		slog.Error("timeout waiting for response", "type", proto.MessageName(msg), "responseTypeID", responseTypeID)
		return nil, context.DeadlineExceeded
	}
}

func (c *ESPHomeClient) sendWithTypeID(msgTypeID uint64, msg proto.Message) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		slog.Error("failed to marshal message", "type", proto.MessageName(msg), "error", err)
		return err
	}

	var buf bytes.Buffer
	buf.WriteByte(0x00)

	varintBuf := make([]byte, 10)
	n := binary.PutUvarint(varintBuf, uint64(len(data)))
	buf.Write(varintBuf[:n])

	n = binary.PutUvarint(varintBuf, msgTypeID)
	buf.Write(varintBuf[:n])

	buf.Write(data)

	frame := buf.Bytes()
	slog.Debug("→ sending raw message", "typeID", msgTypeID, "type", proto.MessageName(msg), "size", len(data), "frame", formatHex(frame))

	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.conn.Write(frame); err != nil {
		slog.Error("send failed", "type", proto.MessageName(msg), "error", err)
		return err
	}

	return nil
}

func (c *ESPHomeClient) SendMessage(msgTypeID uint64, msg proto.Message) error {
	return c.sendWithTypeID(msgTypeID, msg)
}

func (c *ESPHomeClient) SendMediaPlayerCommand(key uint32, command api.MediaPlayerCommand) error {
	slog.Debug("→ MediaPlayerCommand", "key", key, "command", command)

	msg := &api.MediaPlayerCommandRequest{
		Key:        key,
		HasCommand: true,
		Command:    command,
	}

	if err := c.SendMessage(msgMediaPlayerCommandRequest, msg); err != nil {
		slog.Error("failed to send MediaPlayerCommand", "error", err)
		return err
	}

	slog.Debug("MediaPlayerCommand sent", "key", key, "command", command)
	return nil
}

func (c *ESPHomeClient) SendMediaPlayerVolume(key uint32, volume float32) error {
	slog.Debug("→ MediaPlayerVolume", "key", key, "volume", volume)

	msg := &api.MediaPlayerCommandRequest{
		Key:       key,
		HasVolume: true,
		Volume:    volume,
	}

	if err := c.SendMessage(msgMediaPlayerCommandRequest, msg); err != nil {
		slog.Error("failed to send MediaPlayerVolume", "error", err)
		return err
	}

	slog.Debug("MediaPlayerVolume sent", "key", key, "volume", volume)
	return nil
}

// SendLightRequest sends a prepared light command to the device.
func (c *ESPHomeClient) SendLightRequest(msg *api.LightCommandRequest) error {
	if err := c.SendMessage(msgLightCommandRequest, msg); err != nil {
		return fmt.Errorf("sending light request: %w", err)
	}

	return nil
}

// SendMediaPlayerRequest sends a prepared media player command to the device.
func (c *ESPHomeClient) SendMediaPlayerRequest(msg *api.MediaPlayerCommandRequest) error {
	if err := c.SendMessage(msgMediaPlayerCommandRequest, msg); err != nil {
		return fmt.Errorf("sending media player request: %w", err)
	}

	return nil
}

func (c *ESPHomeClient) sendWithApiConn(msg proto.Message) error {
	slog.Debug("→ sending via apiConn", "type", proto.MessageName(msg))

	c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := c.apiConn.Write(msg); err != nil {
		slog.Error("apiConn write failed", "type", proto.MessageName(msg), "error", err)
		return err
	}

	return nil
}

func formatHex(data []byte) string {
	const hexChars = "0123456789abcdef"
	result := make([]byte, len(data)*2)
	for i, b := range data {
		result[i*2] = hexChars[b>>4]
		result[i*2+1] = hexChars[b&0x0f]
	}
	return string(result)
}

func (c *ESPHomeClient) SubscribeVoiceAssistant() error {
	slog.Debug("→ SubscribeVoiceAssistant")

	req := &api.SubscribeVoiceAssistantRequest{
		Subscribe: true,
		Flags:     uint32(api.VoiceAssistantSubscribeFlag_VOICE_ASSISTANT_SUBSCRIBE_API_AUDIO),
	}

	if err := c.sendWithTypeID(msgSubscribeVoiceAssistant, req); err != nil {
		slog.Error("SubscribeVoiceAssistant failed", "error", err)
		return err
	}

	slog.Info("subscribed to voice assistant")
	return nil
}

func (c *ESPHomeClient) StartVoiceAssistant() error {
	slog.Debug("→ VoiceAssistantRequest (start)")

	req := &api.VoiceAssistantRequest{
		Start:          true,
		ConversationId: "",
		Flags:          uint32(api.VoiceAssistantRequestFlag_VOICE_ASSISTANT_REQUEST_USE_WAKE_WORD),
		AudioSettings: &api.VoiceAssistantAudioSettings{
			NoiseSuppressionLevel: 0,
			AutoGain:              0,
			VolumeMultiplier:      0,
		},
		WakeWordPhrase: "",
	}

	if err := c.sendWithTypeID(msgVoiceAssistantRequest, req); err != nil {
		slog.Error("StartVoiceAssistant failed", "error", err)
		return err
	}

	slog.Info("voice assistant started")
	return nil
}

func (c *ESPHomeClient) Messages() <-chan proto.Message {
	return c.msgChan
}

func (c *ESPHomeClient) Done() <-chan struct{} {
	return c.stopChan
}

func (c *ESPHomeClient) ConnectionLost() <-chan struct{} {
	return c.disconnected
}

func (c *ESPHomeClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil
	}

	c.closed = true

	c.pendingMu.Lock()
	for _, req := range c.pendingReqs {
		close(req.responseChan)
	}
	c.pendingReqs = make(map[uint64]*pendingRequest)
	c.pendingMu.Unlock()

	close(c.stopChan)

	// conn stays set: senders read it without the lock, and a closed conn fails their writes.
	if c.conn != nil {
		if err := c.conn.Close(); err != nil {
			slog.Debug("closing ESPHome connection", "error", err)
		}
	}

	c.wg.Wait()

	close(c.msgChan)

	return nil
}
