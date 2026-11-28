package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Sink delivers a reply to one channel's user.
type Sink interface {
	Deliver(ctx context.Context, reply Reply) error
}

// Observer is told about voice exchanges, so other channels can follow along.
// Observe runs on the agent's single worker goroutine and has no context, so it
// must not block: a slow observer would stop the whole agent.
type Observer interface {
	Observe(ex Exchange)
}

// Speaker plays a reply aloud, outside the origin channel's own sink.
type Speaker interface {
	Speak(ctx context.Context, text string) error
}

// Outbox sends the agent's answers out.
type Outbox interface {
	Send(ctx context.Context, ex Exchange) error
}

// Router is an Outbox that delivers by origin channel and mirrors voice
// exchanges to observers.
type Router struct {
	mu        sync.RWMutex
	sinks     map[Channel]Sink
	observers []Observer
	speaker   Speaker
}

// NewRouter returns an empty router.
func NewRouter() *Router {
	return &Router{sinks: make(map[Channel]Sink)}
}

// Register sets the sink for ch, replacing any earlier one.
func (r *Router) Register(ch Channel, sink Sink) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sinks[ch] = sink
}

// AddObserver adds an observer of voice exchanges.
func (r *Router) AddObserver(o Observer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.observers = append(r.observers, o)
}

// SetSpeaker sets the speaker used for replies that ask to be spoken.
func (r *Router) SetSpeaker(s Speaker) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.speaker = s
}

// Send delivers ex to the sink of its origin channel, mirrors voice exchanges to the
// observers and speaks replies that ask for it. It returns the delivery and speaker errors.
func (r *Router) Send(ctx context.Context, ex Exchange) error {
	channel := ex.Message.Origin.Channel

	r.mu.RLock()
	sink := r.sinks[channel]
	observers := append([]Observer(nil), r.observers...)
	speaker := r.speaker
	r.mu.RUnlock()

	var err error
	if sink == nil {
		err = fmt.Errorf("%w: %s", ErrNoSink, channel)
	} else if deliverErr := sink.Deliver(ctx, ex.Reply); deliverErr != nil {
		err = fmt.Errorf("delivering reply to %s: %w", ex.Message.Origin, deliverErr)
	}

	if channel != ChannelVoice && ex.Reply.Speak && ex.Reply.Text != "" && speaker != nil {
		if speakErr := speaker.Speak(ctx, ex.Reply.Text); speakErr != nil {
			err = errors.Join(err, fmt.Errorf("speaking reply to %s: %w", ex.Message.Origin, speakErr))
		}
	}

	if channel == ChannelVoice {
		for _, o := range observers {
			o.Observe(ex)
		}
	}
	return err
}
