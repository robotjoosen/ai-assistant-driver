package agent

import "context"

// Inbox queues messages for the worker.
type Inbox interface {
	// Put queues msg without blocking, returning ErrInboxFull when there is no room.
	Put(msg Message) error
	// Next blocks until a message is available or ctx is done.
	Next(ctx context.Context) (Message, error)
}

// ChannelInbox is an Inbox backed by a buffered channel. The channel is never
// closed: producers can come and go, and Next stops through its context.
type ChannelInbox struct {
	messages chan Message
}

// NewChannelInbox returns an inbox that holds up to size queued messages.
func NewChannelInbox(size int) *ChannelInbox {
	return &ChannelInbox{messages: make(chan Message, size)}
}

// Put queues msg, or returns ErrInboxFull.
func (i *ChannelInbox) Put(msg Message) error {
	select {
	case i.messages <- msg:
		return nil
	default:
		return ErrInboxFull
	}
}

// Next returns the oldest queued message, or ctx's error once ctx is done.
func (i *ChannelInbox) Next(ctx context.Context) (Message, error) {
	select {
	case msg := <-i.messages:
		return msg, nil
	case <-ctx.Done():
		return Message{}, ctx.Err()
	}
}
