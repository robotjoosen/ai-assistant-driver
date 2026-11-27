package agent

import (
	"context"
	"errors"
	"testing"
)

func TestChannelInbox_FullReturnsErrInboxFull(t *testing.T) {
	inbox := NewChannelInbox(1)

	if err := inbox.Put(Message{ID: "a"}); err != nil {
		t.Fatalf("first Put() error = %v", err)
	}
	if err := inbox.Put(Message{ID: "b"}); !errors.Is(err, ErrInboxFull) {
		t.Fatalf("second Put() error = %v, want ErrInboxFull", err)
	}
}

func TestChannelInbox_NextHonoursContext(t *testing.T) {
	inbox := NewChannelInbox(1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := inbox.Next(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Next() error = %v, want context.Canceled", err)
	}
}

func TestChannelInbox_NextReturnsPutMessage(t *testing.T) {
	inbox := NewChannelInbox(1)
	if err := inbox.Put(Message{ID: "a"}); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	msg, err := inbox.Next(context.Background())
	if err != nil || msg.ID != "a" {
		t.Fatalf("Next() = %v, %v, want message a", msg, err)
	}
}
