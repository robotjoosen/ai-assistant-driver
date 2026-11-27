package agent

import (
	"context"
	"errors"
	"testing"
)

type fakeSink struct {
	replies []Reply
	err     error
}

func (s *fakeSink) Deliver(_ context.Context, reply Reply) error {
	s.replies = append(s.replies, reply)
	return s.err
}

type fakeObserver struct {
	exchanges []Exchange
}

func (o *fakeObserver) Observe(ex Exchange) {
	o.exchanges = append(o.exchanges, ex)
}

func exchangeFrom(origin Origin) Exchange {
	return Exchange{
		Message: Message{ID: "m1", Origin: origin, Text: "question"},
		Reply:   Reply{InReplyTo: "m1", Origin: origin, Text: "answer"},
	}
}

var (
	voiceOrigin = Origin{Channel: ChannelVoice}
	sshOrigin   = Origin{Channel: ChannelSSH, Session: "s1"}
)

func TestRouter_RoutesByOrigin(t *testing.T) {
	router := NewRouter()
	voice, ssh := &fakeSink{}, &fakeSink{}
	router.Register(ChannelVoice, voice)
	router.Register(ChannelSSH, ssh)

	if err := router.Send(context.Background(), exchangeFrom(sshOrigin)); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if len(ssh.replies) != 1 || len(voice.replies) != 0 {
		t.Fatalf("ssh got %d, voice got %d replies, want 1 and 0", len(ssh.replies), len(voice.replies))
	}
	if err := router.Send(context.Background(), exchangeFrom(voiceOrigin)); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if len(ssh.replies) != 1 || len(voice.replies) != 1 {
		t.Fatalf("ssh got %d, voice got %d replies, want 1 and 1", len(ssh.replies), len(voice.replies))
	}
}

func TestRouter_SSHExchangeNeverReachesVoiceSink(t *testing.T) {
	router := NewRouter()
	voice, ssh, observer := &fakeSink{}, &fakeSink{}, &fakeObserver{}
	router.Register(ChannelVoice, voice)
	router.Register(ChannelSSH, ssh)
	router.AddObserver(observer)

	if err := router.Send(context.Background(), exchangeFrom(sshOrigin)); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if len(voice.replies) != 0 {
		t.Errorf("voice sink got %d replies, want 0", len(voice.replies))
	}
	if len(observer.exchanges) != 0 {
		t.Errorf("observer saw %d exchanges, want 0", len(observer.exchanges))
	}
}

func TestRouter_VoiceExchangeIsMirroredToObservers(t *testing.T) {
	router := NewRouter()
	router.Register(ChannelVoice, &fakeSink{})
	first, second := &fakeObserver{}, &fakeObserver{}
	router.AddObserver(first)
	router.AddObserver(second)

	if err := router.Send(context.Background(), exchangeFrom(voiceOrigin)); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	for i, o := range []*fakeObserver{first, second} {
		if len(o.exchanges) != 1 || o.exchanges[0].Reply.Text != "answer" {
			t.Errorf("observer %d saw %v, want the voice exchange", i, o.exchanges)
		}
	}
}

func TestRouter_MirrorsEvenWhenVoiceDeliveryFails(t *testing.T) {
	router := NewRouter()
	deliveryErr := errors.New("speaker offline")
	router.Register(ChannelVoice, &fakeSink{err: deliveryErr})
	observer := &fakeObserver{}
	router.AddObserver(observer)

	err := router.Send(context.Background(), exchangeFrom(voiceOrigin))
	if !errors.Is(err, deliveryErr) {
		t.Fatalf("Send() error = %v, want %v", err, deliveryErr)
	}
	if len(observer.exchanges) != 1 {
		t.Fatalf("observer saw %d exchanges, want 1", len(observer.exchanges))
	}
}

func TestRouter_NoSinkReturnsErrNoSink(t *testing.T) {
	router := NewRouter()

	err := router.Send(context.Background(), exchangeFrom(sshOrigin))
	if !errors.Is(err, ErrNoSink) {
		t.Fatalf("Send() error = %v, want ErrNoSink", err)
	}
}
