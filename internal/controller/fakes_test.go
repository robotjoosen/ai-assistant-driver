package controller

import (
	"context"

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
type fakeWAVServer struct {
	path string
	url  string
}

func (f *fakeWAVServer) ServeWAV(filePath string) (string, func(), error) {
	f.path = filePath

	return f.url, func() {}, nil
}

type fakeTranscriber struct {
	text    string
	silence bool
}

func (f *fakeTranscriber) SendAudio([]byte) error { return nil }
func (f *fakeTranscriber) SendAudioStop() error   { return nil }
func (f *fakeTranscriber) Recv() (*stt.Transcript, error) {
	return &stt.Transcript{Text: f.text, IsFinal: true}, nil
}
func (f *fakeTranscriber) Close() error          { return nil }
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
