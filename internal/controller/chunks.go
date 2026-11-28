package controller

import (
	"context"
	"log/slog"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/phases"
)

// minChunkChars is the shortest piece of a reply that is spoken as its own file, so the
// device is not fed many tiny files with a gap after each.
const minChunkChars = 60

// chunkResult is one synthesized piece of a chunked reply, sent from the synthesis
// goroutine to Run.
type chunkResult struct {
	token   uint64
	url     string
	cleanup func()
	err     error
	last    bool
}

// replyChunks returns the pieces to speak one after another, or nil when the reply is
// spoken as one file (chunking off, or a reply too short to split).
func (c *Controller) replyChunks() []string {
	if !c.config.ChunkedTTS {
		return nil
	}

	chunks := phases.SplitSentences(c.llmResponse, minChunkChars)
	if len(chunks) < 2 {
		return nil
	}

	return chunks
}

// chunking reports whether the rest of a chunked reply is still being synthesized or queued.
func (c *Controller) chunking() bool {
	return c.chunkCancel != nil
}

// startChunks synthesizes texts in the background; each result comes back through
// chunkResults and is queued on the device by handleChunk. The first piece was already
// handed over with the TTS-end command.
func (c *Controller) startChunks(texts []string) {
	c.endChunks()

	ctx, cancel := context.WithCancel(context.Background())
	c.chunkCancel = cancel

	go c.synthesizeChunks(ctx, c.chunkToken, texts)
}

func (c *Controller) synthesizeChunks(ctx context.Context, token uint64, texts []string) {
	for i, text := range texts {
		started := time.Now()

		url, cleanup, err := phases.SynthesizeToURL(
			ctx, c.config.TTSSynthesizer, c.config.WAVServer, c.config.Conversational.StoragePath, text)
		slog.Info("chunk synthesized",
			slog.Int("chunk", i+1), slog.Int("of", len(texts)),
			slog.Int64("duration_ms", time.Since(started).Milliseconds()))

		select {
		case c.chunkResults <- chunkResult{token: token, url: url, cleanup: cleanup, err: err, last: i == len(texts)-1}:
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

// endChunks forgets the chunked reply in flight. Results already on their way carry the
// old token and are discarded by handleChunk.
func (c *Controller) endChunks() {
	if c.chunkCancel != nil {
		c.chunkCancel()
		c.chunkCancel = nil
	}

	c.chunkToken++
	c.chunksDone = false
	c.playerIdle = false
}

// handleChunk queues a synthesized piece on the device: behind the one playing, or as a new
// playback when the device already ran dry.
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
	c.stopPlaybackTimer()
	c.playbackTimer = time.NewTimer(c.config.PlaybackTimeout)

	if res.last {
		c.chunksDone = true
	}
}
