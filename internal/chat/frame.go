// Package chat is the typed (SSH) channel: a unix socket server that feeds the
// agent inbox, and the client behind the "chat" subcommand.
package chat

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvSocketPath names the environment variable holding the socket path.
const EnvSocketPath = "CHAT_SOCKET_PATH"

// maxLineBytes is the longest line (one JSON frame) either side accepts.
const maxLineBytes = 1 << 20

// Frame kinds.
const (
	// KindMessage is sent by the client: Text is what the user typed.
	KindMessage = "message"
	// KindSpeak is sent by the client to turn spoken replies on or off for its
	// session: Text is "on" or "off".
	KindSpeak = "speak"
	// KindReply is the agent's answer to a typed message.
	KindReply = "reply"
	// KindVoice mirrors a voice exchange: User is what was said, Text the answer.
	KindVoice = "voice"
	// KindError reports a problem to the client.
	KindError = "error"
	// KindNotice is a short human-readable status, such as the answer to a speak frame.
	KindNotice = "notice"
)

// Frame is one JSON object per line on the socket.
type Frame struct {
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	User string `json:"user,omitempty"`
}

// DefaultSocketPath returns $XDG_RUNTIME_DIR/ai-assistant-driver.sock when set,
// else a per-user file in the temp directory.
func DefaultSocketPath() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "ai-assistant-driver.sock")
	}

	return filepath.Join(os.TempDir(), fmt.Sprintf("ai-assistant-driver-%d.sock", os.Getuid()))
}
