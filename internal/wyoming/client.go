package wyoming

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"
)

type Client struct {
	conn   net.Conn
	reader *bufio.Reader
}

func NewClient(host string, port int) (*Client, error) {
	address := net.JoinHostPort(host, fmt.Sprintf("%d", port))

	slog.Debug("connecting to Wyoming service", "address", address)

	conn, err := net.DialTimeout("tcp", address, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to Wyoming service: %w", err)
	}

	if tcpConn, ok := conn.(*net.TCPConn); ok {
		if err := tcpConn.SetKeepAlive(true); err != nil {
			slog.Warn("enabling TCP keepalive", "error", err)
		}
		if err := tcpConn.SetKeepAlivePeriod(30 * time.Second); err != nil {
			slog.Warn("setting TCP keepalive period", "error", err)
		}
	}

	slog.Debug("connected to Wyoming service")

	return newClient(conn), nil
}

// Limits on what a server may announce, so a corrupt or hostile header cannot make the client
// allocate without bound. Piper and Whisper send headers of a few hundred bytes and audio chunks
// of a few kilobytes.
const (
	maxHeaderLine    = 64 * 1024
	maxDataLength    = 1 << 20
	maxPayloadLength = 16 << 20
)

func newClient(conn net.Conn) *Client {
	return &Client{conn: conn, reader: bufio.NewReaderSize(conn, maxHeaderLine)}
}

func (c *Client) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

type jsonEvent struct {
	Type          string          `json:"type"`
	Data          json.RawMessage `json:"data,omitempty"`
	DataLength    int             `json:"data_length"`
	PayloadLength int             `json:"payload_length"`
}

func (c *Client) WriteEvent(event *Event, payload []byte) error {
	eventData, err := json.Marshal(event.Data)
	if err != nil {
		return fmt.Errorf("failed to marshal event data: %w", err)
	}

	payloadLen := len(payload)
	dataLen := len(eventData)

	slog.Debug("writing event", "type", event.Type, "data_len", dataLen, "payload_len", payloadLen)
	slog.Debug("event data JSON", "json", string(eventData))

	jsonEvt := jsonEvent{
		Type:          string(event.Type),
		DataLength:    dataLen,
		PayloadLength: payloadLen,
	}

	jsonLine, err := json.Marshal(jsonEvt)
	if err != nil {
		return fmt.Errorf("failed to marshal json event: %w", err)
	}

	slog.Debug("JSON line", "json", string(jsonLine))

	if err := c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return fmt.Errorf("failed to set write deadline: %w", err)
	}

	if _, err := c.conn.Write(jsonLine); err != nil {
		return fmt.Errorf("failed to write json line: %w", err)
	}

	if _, err := c.conn.Write([]byte("\n")); err != nil {
		return fmt.Errorf("failed to write newline: %w", err)
	}

	if dataLen > 0 {
		slog.Debug("writing event data", "bytes", dataLen)
		if _, err := c.conn.Write(eventData); err != nil {
			return fmt.Errorf("failed to write event data: %w", err)
		}
	}

	if payloadLen > 0 {
		slog.Debug("writing payload", "bytes", payloadLen)
		if _, err := c.conn.Write(payload); err != nil {
			return fmt.Errorf("failed to write payload: %w", err)
		}
	}

	slog.Debug("event written successfully", "type", event.Type)

	return nil
}

func (c *Client) ReadEvent() (*Event, []byte, error) {
	slog.Debug("waiting for event")

	line, err := c.reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return nil, nil, fmt.Errorf("header line longer than %d bytes", maxHeaderLine)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read json line: %w", err)
	}

	var jsonEvt jsonEvent
	if err := json.Unmarshal(line, &jsonEvt); err != nil {
		return nil, nil, fmt.Errorf("failed to parse json event: %w", err)
	}

	slog.Debug("header received", "type", jsonEvt.Type, "data_len", jsonEvt.DataLength, "payload_len", jsonEvt.PayloadLength)

	if jsonEvt.DataLength < 0 || jsonEvt.DataLength > maxDataLength {
		return nil, nil, fmt.Errorf("%s event: data length %d outside 0 to %d bytes",
			jsonEvt.Type, jsonEvt.DataLength, maxDataLength)
	}
	if jsonEvt.PayloadLength < 0 || jsonEvt.PayloadLength > maxPayloadLength {
		return nil, nil, fmt.Errorf("%s event: payload length %d outside 0 to %d bytes",
			jsonEvt.Type, jsonEvt.PayloadLength, maxPayloadLength)
	}

	event := &Event{
		Type: EventType(jsonEvt.Type),
	}

	if jsonEvt.DataLength > 0 {
		dataBytes := make([]byte, jsonEvt.DataLength)
		if _, err := io.ReadFull(c.reader, dataBytes); err != nil {
			return nil, nil, fmt.Errorf("failed to read event data: %w", err)
		}
		slog.Debug("read event data", "bytes", jsonEvt.DataLength, "data", string(dataBytes))
		if err := json.Unmarshal(dataBytes, &event.Data); err != nil {
			return nil, nil, fmt.Errorf("failed to parse event data: %w", err)
		}
	}

	var payload []byte
	if jsonEvt.PayloadLength > 0 {
		payload = make([]byte, jsonEvt.PayloadLength)
		if _, err := io.ReadFull(c.reader, payload); err != nil {
			return nil, nil, fmt.Errorf("failed to read payload: %w", err)
		}
	}

	slog.Debug("event received", "type", event.Type)

	return event, payload, nil
}

func (c *Client) ReadEventWithTimeout(timeout time.Duration) (*Event, []byte, error) {
	if err := c.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, nil, fmt.Errorf("failed to set read deadline: %w", err)
	}

	return c.ReadEvent()
}
