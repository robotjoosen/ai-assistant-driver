package controller

import (
	"context"
	"log/slog"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/phases"
)

// The first piece of a reply is short, so speech starts as soon as it is synthesized; the rest
// are longer, so the device is not fed many tiny files.
const (
	firstChunkChars = 30
	minChunkChars   = 60
)

type chunkResult struct {
	token    uint64
	url      string
	cleanup  func()
	duration time.Duration
	err      error
	last     bool
}

// speechChunks splits text into the pieces to speak one after another, or returns nil when it
// should be spoken as one file: chunking is off or the text is short.
func (c *Controller) speechChunks(text string) []string {
	if !c.config.ChunkedTTS {
		return nil
	}

	chunks := phases.SplitSentences(text, firstChunkChars, minChunkChars)
	if len(chunks) < 2 {
		return nil
	}

	return chunks
}

func (c *Controller) chunking() bool {
	return c.chunkCancel != nil
}

func (c *Controller) startChunks(texts []string) {
	c.endChunks()

	ctx, cancel := context.WithCancel(context.Background())
	c.chunkCancel = cancel

	go c.synthesizeChunks(ctx, c.chunkToken, texts)
}

func (c *Controller) synthesizeChunks(ctx context.Context, token uint64, texts []string) {
	for i, text := range texts {
		// The result send below races ctx.Done() on a buffered channel, so it cannot stop the loop.
		if ctx.Err() != nil {
			return
		}

		started := time.Now()

		url, cleanup, duration, err := phases.SynthesizeToURL(
			ctx, c.config.TTSSynthesizer, c.config.WAVServer, c.config.StoragePath, text)
		slog.Info("chunk synthesized",
			slog.Int("chunk", i+1), slog.Int("of", len(texts)),
			slog.Int64("duration_ms", time.Since(started).Milliseconds()))

		select {
		case c.chunkResults <- chunkResult{token: token, url: url, cleanup: cleanup, duration: duration, err: err, last: i == len(texts)-1}:
		case <-ctx.Done():
			if cleanup != nil {
				cleanup()
			}

			return
		}

		if err != nil {
			return
		}
	}
}

func (c *Controller) endChunks() {
	if c.chunkCancel != nil {
		c.chunkCancel()
		c.chunkCancel = nil
	}

	c.chunkToken++
	c.chunksDone = false
	c.playerIdle = false
}

func (c *Controller) handleChunk(res chunkResult) {
	if res.token != c.chunkToken || !c.chunking() {
		if res.cleanup != nil {
			res.cleanup()
		}

		return
	}

	key := c.getMediaPlayerKey()
	if res.err != nil || key == 0 {
		slog.Error("the rest of the reply is not spoken", "error", res.err, "media_player_ready", key != 0)

		if res.cleanup != nil {
			res.cleanup()
		}

		c.chunksDone = true
		if c.playerIdle {
			c.finishPlayback()
		}

		return
	}

	previous := c.ttsCleanup
	c.ttsCleanup = func() {
		if previous != nil {
			previous()
		}

		res.cleanup()
	}

	c.commands <- esphome.Command{
		Type:    esphome.CommandPlayMedia,
		Payload: esphome.PlayMediaPayload{Key: key, URL: res.url, Enqueue: !c.playerIdle},
	}
	slog.Info("chunk queued", "enqueued", !c.playerIdle, "last", res.last)

	c.playerIdle = false
	c.armPlaybackTimer(res.duration)

	if res.last {
		c.chunksDone = true
	}
}
