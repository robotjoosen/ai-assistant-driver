package controller

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/agent"
	"github.com/robotjoosen/ai-assistant-driver/internal/esphome"
	"github.com/robotjoosen/ai-assistant-driver/internal/phases"
)

// DefaultAnnounceQueueTimeout is how long an announcement may wait for an idle device when
// Config.AnnounceQueueTimeout is not set.
const DefaultAnnounceQueueTimeout = 30 * time.Second

const (
	// announceRequestBuffer is how many Speak calls can be waiting for Run to pick them up.
	announceRequestBuffer = 4
	// maxPendingAnnouncements bounds the queue of announcements waiting for an idle device.
	maxPendingAnnouncements = 3
)

var (
	// ErrAnnounceQueueFull is returned by Speak when too many announcements are waiting.
	ErrAnnounceQueueFull = errors.New("announcement queue full")
	// ErrEmptyAnnouncement is returned by Speak for text without content.
	ErrEmptyAnnouncement = errors.New("announcement text is empty")
)

var _ agent.Speaker = (*Controller)(nil)

// announcement is a text waiting for an idle device.
type announcement struct {
	text     string
	queuedAt time.Time
}

// Speak queues text to be played on the device as an announcement. It never blocks on
// synthesis or the device, so it is safe to call from the agent goroutine.
func (c *Controller) Speak(ctx context.Context, text string) error {
	if strings.TrimSpace(text) == "" {
		return ErrEmptyAnnouncement
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("queueing announcement: %w", err)
	}

	select {
	case c.announceRequests <- text:
		return nil
	default:
		return ErrAnnounceQueueFull
	}
}

// enqueueAnnouncement adds text to the pending queue, dropping the oldest when it is full.
func (c *Controller) enqueueAnnouncement(text string) {
	if len(c.pendingAnnouncements) >= maxPendingAnnouncements {
		slog.Warn("announcement queue full, dropping the oldest announcement")
		c.pendingAnnouncements = c.pendingAnnouncements[1:]
	}

	c.pendingAnnouncements = append(c.pendingAnnouncements, announcement{text: text, queuedAt: time.Now()})
	c.armAnnounceTimer()
}

// announceExpiry is the expiry timer's channel, or nil (never ready) when nothing is pending.
func (c *Controller) announceExpiry() <-chan time.Time {
	if c.announceTimer == nil {
		return nil
	}

	return c.announceTimer.C
}

// armAnnounceTimer points the single expiry timer at the oldest pending announcement.
func (c *Controller) armAnnounceTimer() {
	if c.announceTimer != nil {
		c.announceTimer.Stop()
		c.announceTimer = nil
	}
	if len(c.pendingAnnouncements) == 0 {
		return
	}

	c.announceTimer = time.NewTimer(time.Until(c.pendingAnnouncements[0].queuedAt.Add(c.config.AnnounceQueueTimeout)))
}

func (c *Controller) handleAnnounceExpiry() {
	c.announceTimer = nil
	c.dropExpiredAnnouncements()
}

func (c *Controller) dropExpiredAnnouncements() {
	dropped := false
	for len(c.pendingAnnouncements) > 0 &&
		time.Since(c.pendingAnnouncements[0].queuedAt) >= c.config.AnnounceQueueTimeout {
		slog.Warn("announcement expired before the device was free, dropping it",
			"timeout", c.config.AnnounceQueueTimeout)
		c.pendingAnnouncements = c.pendingAnnouncements[1:]
		dropped = true
	}

	// Run calls this after every event, so only touch the timer when it has to change.
	if dropped || c.announceTimer == nil {
		c.armAnnounceTimer()
	}
}

// drainAnnouncements starts the next pending announcement once the controller is idle with
// no playback pending. Run calls it after every event, so it also fires after any path back
// to idle.
func (c *Controller) drainAnnouncements() {
	c.dropExpiredAnnouncements()

	for len(c.pendingAnnouncements) > 0 && c.phase == PhaseIdle && c.ttsCleanup == nil {
		next := c.pendingAnnouncements[0]
		c.pendingAnnouncements = c.pendingAnnouncements[1:]
		c.armAnnounceTimer()
		c.startAnnouncement(next.text)
	}
}

// startAnnouncement plays text on the device's media player. A failure drops the announcement.
func (c *Controller) startAnnouncement(text string) {
	key := c.getMediaPlayerKey()
	if key == 0 {
		slog.Warn("media player not ready, dropping announcement")

		return
	}

	url, cleanup, err := phases.SynthesizeToURL(
		context.Background(), c.config.TTSSynthesizer, c.config.WAVServer,
		c.config.Conversational.StoragePath, text)
	if err != nil {
		slog.Error("failed to prepare announcement, dropping it", "error", err)

		return
	}

	c.commands <- esphome.Command{
		Type:    esphome.CommandPlayMedia,
		Payload: esphome.PlayMediaPayload{Key: key, URL: url},
	}
	c.ttsCleanup = cleanup
	c.announcing = true
	c.playbackSeen = false
	c.playbackTimer = time.NewTimer(c.config.PlaybackTimeout)
	slog.Info("announcement started", "text_length", len(text))
}
