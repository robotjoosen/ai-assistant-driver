package controller

import (
	"context"
	"sync/atomic"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
	"github.com/robotjoosen/ai-assistant-driver/internal/stt"
	"github.com/robotjoosen/ai-assistant-driver/internal/tts"
)

type fakeSynthesizer struct {
	audio tts.Audio
}

func (f fakeSynthesizer) Synthesize(_ context.Context, _ string) (tts.Audio, error) {
	return f.audio, nil
}

func (f fakeSynthesizer) Close() error { return nil }

// fakeWAVServer records the path it was asked to serve and answers with url.
// cleanups counts how often the cleanup func it handed out ran.
type fakeWAVServer struct {
	path     string
	url      string
	cleanups atomic.Int32
}

func (f *fakeWAVServer) ServeWAV(filePath string) (string, func(), error) {
	f.path = filePath

	return f.url, func() { f.cleanups.Add(1) }, nil
}

type fakeTranscriber struct {
	text    string
	silence bool
	recvErr error
	closed  int
}

func (f *fakeTranscriber) SendAudio([]byte) error { return nil }
func (f *fakeTranscriber) SendAudioStop() error   { return nil }
func (f *fakeTranscriber) Recv() (*stt.Transcript, error) {
	if f.recvErr != nil {
		return nil, f.recvErr
	}

	return &stt.Transcript{Text: f.text, IsFinal: true}, nil
}
func (f *fakeTranscriber) Close() error {
	f.closed++

	return nil
}
func (f *fakeTranscriber) Reset()                {}
func (f *fakeTranscriber) ResetVAD()             {}
func (f *fakeTranscriber) SilenceDetected() bool { return f.silence }

// fakeInbox records the messages put on it and fails with err when set.
type fakeInbox struct {
	messages []agent.Message
	err      error
}

func (f *fakeInbox) Put(msg agent.Message) error {
	if f.err != nil {
		return f.err
	}
	f.messages = append(f.messages, msg)

	return nil
}

func (f *fakeInbox) Next(ctx context.Context) (agent.Message, error) {
	<-ctx.Done()

	return agent.Message{}, ctx.Err()
}
