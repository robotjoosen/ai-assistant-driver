// Package agent runs one worker that drains an inbox of messages from every
// channel and answers each through an outbox, so voice and SSH share one
// conversation without ever running concurrently.
package agent

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

// Channel names a way of talking to the agent.
type Channel string

const (
	// ChannelVoice is the spoken channel (ESPHome device).
	ChannelVoice Channel = "voice"
	// ChannelSSH is the typed channel.
	ChannelSSH Channel = "ssh"
)

var (
	// ErrInboxFull is returned by Inbox.Put when no more messages fit.
	ErrInboxFull = errors.New("inbox full")
	// ErrNoSink is returned by the router when a channel has no registered sink.
	ErrNoSink = errors.New("no sink registered for channel")
)

// Origin says where a message came from and where its reply goes.
type Origin struct {
	Channel Channel
	Session string
}

// String renders "voice" or "ssh:<session>".
func (o Origin) String() string {
	if o.Session == "" {
		return string(o.Channel)
	}
	return string(o.Channel) + ":" + o.Session
}

// Message is one request to the agent. A zero Deadline means none.
type Message struct {
	ID       string
	Origin   Origin
	Text     string
	At       time.Time
	Deadline time.Time
	// Speak asks for the reply to be spoken as well as delivered to the origin.
	Speak bool
}

// Reply is the agent's answer to one Message.
type Reply struct {
	InReplyTo string
	Origin    Origin
	Text      string
	// Speak is copied from the message: the reply should also be spoken.
	Speak bool
}

// Exchange pairs a message with its reply.
type Exchange struct {
	Message Message
	Reply   Reply
}

// NewMessageID returns a fresh unique message ID.
func NewMessageID() string {
	return uuid.NewString()
}
