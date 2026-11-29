package esphome

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"sync"
	"time"

	"github.com/mycontroller-org/esphome_api/pkg/api"
	"google.golang.org/protobuf/proto"
)

var (
	ErrNotConnected = errors.New("not connected to ESPHome device")
	ErrNoAddress    = errors.New("no ESPHome device address known yet")
)

type ReconnectConfig struct {
	InitialDelay time.Duration
	MaxDelay     time.Duration
	Multiplier   float64
}

func DefaultReconnectConfig() ReconnectConfig {
	return ReconnectConfig{
		// A failed dial to a vanished LAN host already takes about 3 s (no route to host), so
		// a low cap keeps the wait after the device returns to a few seconds, not 30.
		InitialDelay: 500 * time.Millisecond,
		MaxDelay:     5 * time.Second,
		Multiplier:   2.0,
	}
}

// discoveredMaxDelay caps the timed retry when mDNS discovery is on.
const discoveredMaxDelay = 30 * time.Second

type VoiceAssistantPhase int

const (
	VoiceAssistantPhaseIdle VoiceAssistantPhase = iota
	VoiceAssistantPhaseListening
	VoiceAssistantPhaseThinking
	VoiceAssistantPhaseReply
	VoiceAssistantPhaseError
	VoiceAssistantPhaseMuted
	VoiceAssistantPhaseNotReady
	// VoiceAssistantPhaseStopped is the device asking to stop the run.
	VoiceAssistantPhaseStopped
)

func (p VoiceAssistantPhase) String() string {
	switch p {
	case VoiceAssistantPhaseIdle:
		return "idle"
	case VoiceAssistantPhaseListening:
		return "listening"
	case VoiceAssistantPhaseThinking:
		return "thinking"
	case VoiceAssistantPhaseReply:
		return "reply"
	case VoiceAssistantPhaseError:
		return "error"
	case VoiceAssistantPhaseMuted:
		return "muted"
	case VoiceAssistantPhaseNotReady:
		return "not_ready"
	case VoiceAssistantPhaseStopped:
		return "stopped"
	default:
		return "unknown"
	}
}

type VoiceAssistantEvent struct {
	Phase VoiceAssistantPhase
	Error string
}

type AudioEvent struct {
	Data []byte
	End  bool
}

type MediaPlayerEvent struct {
	Key    uint32
	State  string
	Volume float32
	Muted  bool
}

type Client struct {
	mu                   sync.Mutex
	addrMu               sync.RWMutex
	address              string
	wake                 chan struct{}
	connected            bool
	closed               bool
	esphomeClient        *ESPHomeClient
	eventChannel         chan VoiceAssistantEvent
	audioChannel         chan AudioEvent
	mediaPlayerChannel   chan MediaPlayerEvent
	commandChannel       chan Command
	commandsOnce         sync.Once
	stopChannel          chan struct{}
	binarySensorEntities map[uint32]string
	mediaPlayerKey       uint32
	lightKeys            map[string]uint32
	buttonLastState      map[uint32]bool
	reconnectConfig      ReconnectConfig
	ctx                  context.Context
	cancel               context.CancelFunc
}

func NewClient(address string, reconnectConfig ...ReconnectConfig) *Client {
	cfg := DefaultReconnectConfig()
	if len(reconnectConfig) > 0 {
		cfg = reconnectConfig[0]
	}

	ctx, cancel := context.WithCancel(context.Background())

	return &Client{
		address:              address,
		wake:                 make(chan struct{}, 1),
		eventChannel:         make(chan VoiceAssistantEvent, 10),
		audioChannel:         make(chan AudioEvent, 100),
		mediaPlayerChannel:   make(chan MediaPlayerEvent, 10),
		commandChannel:       make(chan Command, 10),
		stopChannel:          make(chan struct{}),
		binarySensorEntities: make(map[uint32]string),
		lightKeys:            make(map[string]uint32),
		buttonLastState:      make(map[uint32]bool),
		reconnectConfig:      cfg,
		ctx:                  ctx,
		cancel:               cancel,
	}
}

// Address returns the address the client dials: the configured one, or the last one discovered.
func (c *Client) Address() string {
	c.addrMu.RLock()
	defer c.addrMu.RUnlock()

	return c.address
}

// StartDiscovery follows the device called name over mDNS. Each announcement updates the address
// and cuts the current retry wait short, so the client connects as soon as the device is back.
// Discovery does the fast work, so the timed retry only backs the announcements up and slows
// to discoveredMaxDelay. Call it before ConnectWithRetry.
func (c *Client) StartDiscovery(ctx context.Context, name string) {
	c.reconnectConfig.MaxDelay = max(c.reconnectConfig.MaxDelay, discoveredMaxDelay)
	go Discover(ctx, name, c.setAddress)
}

func (c *Client) setAddress(address string) {
	c.addrMu.Lock()
	changed := c.address != address
	c.address = address
	c.addrMu.Unlock()

	if changed {
		slog.Info("discovered ESPHome device", "address", address)
	}

	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.connected {
		return nil
	}

	address := c.Address()
	if address == "" {
		return ErrNoAddress
	}

	slog.Info("connecting to ESPHome device", "address", address)

	esphomeClient := NewESPHomeClient(address)
	esphomeClient.clientID = "ai-assistant-driver"

	if err := esphomeClient.Connect(ctx); err != nil {
		return err
	}

	if err := esphomeClient.Hello(); err != nil {
		esphomeClient.Close()
		return err
	}

	if err := esphomeClient.ListEntities(); err != nil {
		esphomeClient.Close()
		return err
	}

	if err := esphomeClient.SubscribeStates(); err != nil {
		esphomeClient.Close()
		return err
	}

	c.esphomeClient = esphomeClient
	slog.Info("connected to ESPHome device", "address", address)
	c.connected = true

	go c.handleMessages(esphomeClient)
	// One reader for all connections: two would race and could send commands out of order.
	c.commandsOnce.Do(func() { go c.handleCommands() })

	return nil
}

func (c *Client) ConnectWithRetry(ctx context.Context) error {
	delay := c.reconnectConfig.InitialDelay

	for {
		select {
		case <-ctx.Done():
			slog.Info("connection cancelled")
			return ctx.Err()
		default:
		}

		err := c.Connect(ctx)
		if err == nil {
			slog.Info("connected to ESPHome device", "address", c.Address())
			return nil
		}

		slog.Warn("failed to connect to ESPHome device, retrying",
			"address", c.Address(),
			"error", err,
			"next_retry", delay)

		select {
		case <-ctx.Done():
			slog.Info("connection cancelled during retry wait")
			return ctx.Err()
		case <-c.wake:
			// The device was just seen: retry now and keep the delay short, because its API
			// port may open a moment after it announces itself.
			delay = c.reconnectConfig.InitialDelay
			continue
		case <-time.After(delay):
		}

		delay = time.Duration(float64(delay) * c.reconnectConfig.Multiplier)
		if delay > c.reconnectConfig.MaxDelay {
			delay = c.reconnectConfig.MaxDelay
		}
	}
}

func (c *Client) StartReconnectionHandler(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-c.connectionLost():
			}

			slog.Warn("connection lost, attempting to reconnect")
			if err := c.reconnect(ctx); err != nil {
				slog.Error("reconnection failed", "error", err)
				return
			}
		}
	}()
}

// reconnect replaces the lost connection with a subscribed one. A connection that drops before
// the subscribe goes through is replaced again, until ctx ends.
func (c *Client) reconnect(ctx context.Context) error {
	for {
		c.dropConnection()

		if err := c.ConnectWithRetry(ctx); err != nil {
			return err
		}

		slog.Info("successfully reconnected, re-subscribing to voice assistant")
		err := c.SubscribeVoiceAssistant(ctx)
		if err == nil {
			return nil
		}

		slog.Error("failed to re-subscribe to voice assistant, reconnecting", "error", err)
	}
}

func (c *Client) connectionLost() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.esphomeClient.ConnectionLost()
}

// dropConnection closes the current connection, which also ends its handleMessages goroutine.
func (c *Client) dropConnection() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.connected = false
	if c.esphomeClient == nil {
		return
	}

	if err := c.esphomeClient.Close(); err != nil {
		slog.Warn("closing lost ESPHome connection", "error", err)
	}
	c.esphomeClient = nil
}

// handleMessages handles the messages of one connection until it is closed.
func (c *Client) handleMessages(ec *ESPHomeClient) {
	for {
		select {
		case <-c.stopChannel:
			return
		case msg, ok := <-ec.Messages():
			if !ok {
				return
			}
			c.handleMessage(ec, msg)
		}
	}
}

func (c *Client) handleMessage(ec *ESPHomeClient, msg proto.Message) {
	if msg == nil {
		return
	}

	slog.Debug("received message", "type", proto.MessageName(msg))

	switch m := msg.(type) {
	case *api.VoiceAssistantRequest:
		c.handleVoiceAssistantRequest(ec, m)
	case *api.VoiceAssistantEventResponse:
		c.handleVoiceAssistantEvent(m)
	case *api.VoiceAssistantAudio:
		c.handleVoiceAssistantAudio(m)
	case *api.ListEntitiesBinarySensorResponse:
		c.handleListEntitiesBinarySensor(m)
	case *api.ListEntitiesMediaPlayerResponse:
		c.handleListEntitiesMediaPlayer(m)
	case *api.ListEntitiesLightResponse:
		c.handleListEntitiesLight(m)
	case *api.BinarySensorStateResponse:
		c.handleBinarySensorState(m)
	case *api.LightStateResponse:
		c.handleLightState(m)
	case *api.SwitchStateResponse:
		c.handleSwitchState(m)
	case *api.SelectStateResponse:
		c.handleSelectState(m)
	case *api.MediaPlayerStateResponse:
		c.handleMediaPlayerState(m)
	default:
		slog.Debug("unhandled message", "type", proto.MessageName(msg))
	}
}

func (c *Client) handleVoiceAssistantEvent(event *api.VoiceAssistantEventResponse) {
	phase := VoiceAssistantPhaseIdle
	errorMsg := ""

	switch event.EventType {
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_ERROR:
		phase = VoiceAssistantPhaseError
		for _, d := range event.Data {
			if d.Name == "error_code" {
				errorMsg = d.Value
			}
		}
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_START:
		phase = VoiceAssistantPhaseListening
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_VAD_START:
		phase = VoiceAssistantPhaseThinking
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_VAD_END:
		phase = VoiceAssistantPhaseThinking
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_START:
		phase = VoiceAssistantPhaseReply
	case api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_END:
		phase = VoiceAssistantPhaseIdle
	}

	slog.Info("voice assistant event", "phase", phase.String(), "error", errorMsg)

	select {
	case c.eventChannel <- VoiceAssistantEvent{Phase: phase, Error: errorMsg}:
	default:
		slog.Warn("event channel full, dropping event")
	}
}

func (c *Client) handleVoiceAssistantAudio(audio *api.VoiceAssistantAudio) {
	slog.Debug("received audio", "size", len(audio.Data), "end", audio.End)

	select {
	case c.audioChannel <- AudioEvent{Data: audio.Data, End: audio.End}:
	default:
		slog.Warn("audio channel full, dropping audio")
	}
}

func (c *Client) handleBinarySensorState(state *api.BinarySensorStateResponse) {
	slog.Debug("binary sensor state", "key", state.Key, "state", state.State, "missing", state.MissingState)

	lastState, hadLastState := c.buttonLastState[state.Key]
	if hadLastState && lastState && !state.State {
		entityName := c.binarySensorEntities[state.Key]
		slog.Info("button released", "key", state.Key, "name", entityName)

		c.mu.Lock()
		mediaPlayerKey := c.mediaPlayerKey
		c.mu.Unlock()

		if mediaPlayerKey == 0 {
			slog.Warn("media player key not known, cannot send volume command")
			return
		}

		commandType := CommandVolumeUp
		if entityName != "" && containsLower(entityName, "left") {
			commandType = CommandVolumeDown
		}

		select {
		case c.commandChannel <- Command{Type: commandType, Payload: MediaPlayerCommandPayload{Key: mediaPlayerKey}}:
		default:
			slog.Warn("command channel full, dropping command")
		}
	}

	c.buttonLastState[state.Key] = state.State
}

func (c *Client) handleListEntitiesBinarySensor(resp *api.ListEntitiesBinarySensorResponse) {
	slog.Debug("listed binary sensor entity", "key", resp.Key, "name", resp.Name)
	c.binarySensorEntities[resp.Key] = resp.Name
}

func (c *Client) handleListEntitiesMediaPlayer(resp *api.ListEntitiesMediaPlayerResponse) {
	slog.Debug("listed media player entity", "key", resp.Key, "name", resp.Name)
	c.mu.Lock()
	c.mediaPlayerKey = resp.Key
	c.mu.Unlock()
}

func (c *Client) handleListEntitiesLight(resp *api.ListEntitiesLightResponse) {
	slog.Debug("listed light entity", "key", resp.Key, "name", resp.Name)
	c.mu.Lock()
	c.lightKeys[resp.Name] = resp.Key
	c.mu.Unlock()
}

func (c *Client) handleLightState(state *api.LightStateResponse) {
	slog.Debug("light state", "key", state.Key, "state", state.State, "brightness", state.Brightness, "effect", state.Effect)
}

func (c *Client) handleSwitchState(state *api.SwitchStateResponse) {
	slog.Debug("switch state", "key", state.Key, "state", state.State)
}

func (c *Client) handleSelectState(state *api.SelectStateResponse) {
	slog.Debug("select state", "key", state.Key, "state", state.State, "missing", state.MissingState)
}

func (c *Client) handleMediaPlayerState(state *api.MediaPlayerStateResponse) {
	slog.Debug("media player state", "key", state.Key, "state", state.State, "volume", state.Volume, "muted", state.Muted)

	select {
	case c.mediaPlayerChannel <- MediaPlayerEvent{
		Key:    state.Key,
		State:  state.State.String(),
		Volume: state.Volume,
		Muted:  state.Muted,
	}:
	default:
		slog.Warn("media player channel full, dropping event")
	}
}

// handleVoiceAssistantRequest answers on ec, the connection the request came in on.
func (c *Client) handleVoiceAssistantRequest(ec *ESPHomeClient, req *api.VoiceAssistantRequest) {
	if req.Start {
		slog.Info("voice assistant start request received", "conversation_id", req.ConversationId)

		response := &api.VoiceAssistantResponse{
			Port:  0,
			Error: false,
		}

		if err := ec.sendWithTypeID(msgVoiceAssistantResponse, response); err != nil {
			slog.Error("failed to send VoiceAssistantResponse", "error", err)
			return
		}

		slog.Info("sent VoiceAssistantResponse", "port", response.Port)

		select {
		case c.eventChannel <- VoiceAssistantEvent{Phase: VoiceAssistantPhaseListening}:
		default:
			slog.Warn("event channel full, dropping start event")
		}
	} else {
		slog.Info("voice assistant stopped")

		select {
		case c.eventChannel <- VoiceAssistantEvent{Phase: VoiceAssistantPhaseStopped}:
		default:
			slog.Warn("event channel full, dropping stop event")
		}
	}
}

func (c *Client) SubscribeVoiceAssistant(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.connected || c.esphomeClient == nil {
		return ErrNotConnected
	}

	slog.Info("subscribing to voice assistant")

	if err := c.esphomeClient.SubscribeVoiceAssistant(); err != nil {
		slog.Error("SubscribeVoiceAssistant failed", "error", err)
		return err
	}

	slog.Info("subscribed to voice assistant, starting")

	if err := c.esphomeClient.StartVoiceAssistant(); err != nil {
		slog.Error("StartVoiceAssistant failed", "error", err)
		return err
	}

	slog.Info("voice assistant started")
	return nil
}

func (c *Client) Events() <-chan VoiceAssistantEvent {
	return c.eventChannel
}

func (c *Client) AudioEvents() <-chan AudioEvent {
	return c.audioChannel
}

func (c *Client) MediaPlayerEvents() <-chan MediaPlayerEvent {
	return c.mediaPlayerChannel
}

func (c *Client) Commands() chan<- Command {
	return c.commandChannel
}

func (c *Client) MediaPlayerKey() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mediaPlayerKey
}

// LightKey returns the key of the light with the given entity name, or 0 before it was listed.
func (c *Client) LightKey(name string) uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.lightKeys[name]
}

func (c *Client) handleCommands() {
	for {
		select {
		case <-c.stopChannel:
			return
		case cmd := <-c.commandChannel:
			c.processCommand(cmd)
		}
	}
}

func (c *Client) processCommand(cmd Command) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.connected || c.esphomeClient == nil {
		return
	}

	switch cmd.Type {
	case CommandSTTStart:
		c.sendSTTEvent(true)
	case CommandSTTEnd:
		var payload STTEndPayload
		if p, ok := cmd.Payload.(STTEndPayload); ok {
			payload = p
		}
		c.sendSTTEvent(false, payload)
	case CommandVADEnd:
		c.sendVADEnd()
	case CommandTTSStart:
		var payload TTSEndPayload
		if p, ok := cmd.Payload.(TTSEndPayload); ok {
			payload = p
		}
		c.sendTTSEvent(true, payload)
	case CommandTTSEnd:
		var payload TTSEndPayload
		if p, ok := cmd.Payload.(TTSEndPayload); ok {
			payload = p
		}
		c.sendTTSEvent(false, payload)
	case CommandVoiceAssistantStart:
		c.sendVoiceAssistantStart()
	case CommandVoiceAssistantEnd:
		c.sendVoiceAssistantEnd()
	case CommandVolumeUp:
		c.sendMediaPlayerCommand(cmd.Payload, api.MediaPlayerCommand(6))
	case CommandVolumeDown:
		c.sendMediaPlayerCommand(cmd.Payload, api.MediaPlayerCommand(7))
	case CommandVolumeSet:
		var payload VolumeSetPayload
		if p, ok := cmd.Payload.(VolumeSetPayload); ok {
			payload = p
		}
		c.sendMediaPlayerVolume(payload.Key, payload.Level)
	case CommandMediaPlayerControl:
		var payload MediaPlayerControlPayload
		if p, ok := cmd.Payload.(MediaPlayerControlPayload); ok {
			payload = p
		}

		command, known := mediaPlayerCommands[payload.Action]
		if !known {
			slog.Warn("unknown media player action", "action", payload.Action)

			return
		}

		c.sendMediaPlayerCommand(MediaPlayerCommandPayload{Key: payload.Key}, command)
	case CommandLightSet:
		var payload LightPayload
		if p, ok := cmd.Payload.(LightPayload); ok {
			payload = p
		}
		c.sendLight(payload)
	case CommandPlayMedia:
		var payload PlayMediaPayload
		if p, ok := cmd.Payload.(PlayMediaPayload); ok {
			payload = p
		}
		c.sendPlayMedia(payload)
	}
}

// buildLightRequest turns a light on with the given brightness and colour, or off.
func buildLightRequest(payload LightPayload) *api.LightCommandRequest {
	req := &api.LightCommandRequest{Key: payload.Key, HasState: true, State: payload.On}
	if !payload.On {
		return req
	}

	if payload.HasBrightness {
		req.HasBrightness, req.Brightness = true, payload.Brightness
	}

	if payload.HasColor {
		req.HasRgb, req.Red, req.Green, req.Blue = true, payload.Red, payload.Green, payload.Blue
	}

	return req
}

func (c *Client) sendLight(payload LightPayload) {
	if payload.Key == 0 {
		slog.Warn("light key is 0, cannot send light command")
		return
	}

	req := buildLightRequest(payload)
	if err := c.esphomeClient.sendWithTypeID(msgLightCommandRequest, req); err != nil {
		slog.Error("failed to send light command", "error", err)
	}
}

func buildPlayMediaRequest(payload PlayMediaPayload) (*api.MediaPlayerCommandRequest, error) {
	if payload.Key == 0 {
		return nil, errors.New("media player key is 0")
	}
	if payload.URL == "" {
		return nil, errors.New("media url is empty")
	}

	req := &api.MediaPlayerCommandRequest{
		Key:             payload.Key,
		HasMediaUrl:     true,
		MediaUrl:        payload.URL,
		HasAnnouncement: true,
		Announcement:    true,
	}

	if payload.Enqueue {
		req.HasCommand = true
		req.Command = mediaPlayerCommandEnqueue
	}

	return req, nil
}

// mediaPlayerCommands maps each action to its ESPHome API command.
var mediaPlayerCommands = map[MediaPlayerAction]api.MediaPlayerCommand{
	MediaPlayerStop:   api.MediaPlayerCommand_MEDIA_PLAYER_COMMAND_STOP,
	MediaPlayerMute:   api.MediaPlayerCommand_MEDIA_PLAYER_COMMAND_MUTE,
	MediaPlayerUnmute: api.MediaPlayerCommand_MEDIA_PLAYER_COMMAND_UNMUTE,
}

// mediaPlayerCommandEnqueue is MEDIA_PLAYER_COMMAND_ENQUEUE in the ESPHome API.
const mediaPlayerCommandEnqueue = api.MediaPlayerCommand(8)

func (c *Client) sendPlayMedia(payload PlayMediaPayload) {
	req, err := buildPlayMediaRequest(payload)
	if err != nil {
		slog.Warn("cannot play media", "error", err)
		return
	}

	if err := c.esphomeClient.sendWithTypeID(msgMediaPlayerCommandRequest, req); err != nil {
		slog.Error("failed to send play media", "error", err)
		return
	}

	slog.Info("play media announcement sent", "key", payload.Key, "host", urlHost(payload.URL))
}

// urlHost returns only the host of rawURL so logs never carry paths or tokens.
func urlHost(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}

	return parsed.Host
}

func (c *Client) sendMediaPlayerCommand(payload interface{}, command api.MediaPlayerCommand) {
	var mpPayload MediaPlayerCommandPayload
	if p, ok := payload.(MediaPlayerCommandPayload); ok {
		mpPayload = p
	}

	if mpPayload.Key == 0 {
		slog.Warn("media player key is 0, cannot send command")
		return
	}

	req := &api.MediaPlayerCommandRequest{Key: mpPayload.Key, HasCommand: true, Command: command}
	if err := c.esphomeClient.sendWithTypeID(msgMediaPlayerCommandRequest, req); err != nil {
		slog.Error("failed to send media player command", "error", err)
	}
}

func (c *Client) sendMediaPlayerVolume(key uint32, volume float32) {
	if key == 0 {
		slog.Warn("media player key is 0, cannot send volume command")
		return
	}

	req := &api.MediaPlayerCommandRequest{Key: key, HasVolume: true, Volume: volume}
	if err := c.esphomeClient.sendWithTypeID(msgMediaPlayerCommandRequest, req); err != nil {
		slog.Error("failed to send media player volume", "error", err)
	}
}

func (c *Client) sendSTTEvent(start bool, payload ...STTEndPayload) {
	eventType := api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_END
	if start {
		eventType = api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_START
	}

	event := &api.VoiceAssistantEventResponse{
		EventType: eventType,
	}

	if len(payload) > 0 && payload[0].Text != "" {
		event.Data = append(event.Data, &api.VoiceAssistantEventData{
			Name:  "text",
			Value: payload[0].Text,
		})
	}

	slog.Info("sending STT event to ESPHome", "start", start, "has_text", len(payload) > 0 && payload[0].Text != "")

	if err := c.esphomeClient.sendWithTypeID(msgVoiceAssistantEvent, event); err != nil {
		slog.Error("failed to send STT event", "error", err)
	}
}

func (c *Client) sendVADEnd() {
	event := &api.VoiceAssistantEventResponse{
		EventType: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_VAD_END,
	}

	slog.Info("sending VAD end event to ESPHome")

	if err := c.esphomeClient.sendWithTypeID(msgVoiceAssistantEvent, event); err != nil {
		slog.Error("failed to send VAD event", "error", err)
	}
}

func (c *Client) sendTTSEvent(start bool, payload ...TTSEndPayload) {
	eventType := api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_END
	if start {
		eventType = api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_START
	}

	event := &api.VoiceAssistantEventResponse{
		EventType: eventType,
	}

	if len(payload) > 0 {
		p := payload[0]
		if p.Text != "" {
			event.Data = append(event.Data, &api.VoiceAssistantEventData{
				Name:  "text",
				Value: p.Text,
			})
		}
		if !start && p.AudioURL != "" {
			event.Data = append(event.Data, &api.VoiceAssistantEventData{
				Name:  "url",
				Value: p.AudioURL,
			})
		}
	}

	slog.Info("sending TTS event to ESPHome", "start", start)

	if err := c.esphomeClient.sendWithTypeID(msgVoiceAssistantEvent, event); err != nil {
		slog.Error("failed to send TTS event", "error", err)
	}
}

func (c *Client) sendVoiceAssistantEnd() {
	event := &api.VoiceAssistantEventResponse{
		EventType: api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_END,
	}

	slog.Info("sending voice assistant end event to ESPHome")

	if err := c.esphomeClient.sendWithTypeID(msgVoiceAssistantEvent, event); err != nil {
		slog.Error("failed to send voice assistant end event", "error", err)
	}
}

func (c *Client) sendVoiceAssistantStart() {
	req := &api.VoiceAssistantRequest{
		Start: true,
	}

	slog.Info("sending voice assistant start request to ESPHome")

	if err := c.esphomeClient.sendWithTypeID(msgVoiceAssistantRequest, req); err != nil {
		slog.Error("failed to send voice assistant start request", "error", err)
	}
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil
	}

	c.closed = true
	close(c.stopChannel)

	if c.esphomeClient != nil {
		c.esphomeClient.Close()
	}

	close(c.eventChannel)
	close(c.audioChannel)

	c.connected = false
	slog.Info("disconnected from ESPHome device")
	return nil
}
