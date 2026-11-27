package chat

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

// speakUsage is printed locally for a malformed /speak command.
const speakUsage = "usage: /speak on|off"

// parseSpeakCommand recognises the /speak command. A line of exactly two words,
// "/speak on" or "/speak off" (any case), is the command and yields its frame.
// A lone "/speak" or "/speak <other word>" is a malformed command: isSpeak is
// true and frame nil, so the caller prints the usage. Any longer line, even one
// starting with /speak, is an ordinary message.
func parseSpeakCommand(line string) (frame *Frame, isSpeak bool) {
	fields := strings.Fields(strings.ToLower(line))
	if len(fields) == 0 || len(fields) > 2 || fields[0] != "/speak" {
		return nil, false
	}
	if len(fields) == 2 && (fields[1] == "on" || fields[1] == "off") {
		return &Frame{Kind: KindSpeak, Text: fields[1]}, true
	}

	return nil, true
}

// RunClient connects to the daemon's socket, sends each non-blank line of in as
// a message and prints what comes back to out. A "/speak on|off" line toggles
// spoken replies for the session instead of being sent as a message; speak
// starts the session with them on. out must tolerate concurrent single-line
// writes (os.Stdout and io.Pipe do). It returns nil when in ends or ctx is done.
func RunClient(ctx context.Context, socketPath string, in io.Reader, out io.Writer, speak bool) error {
	var dialer net.Dialer

	conn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return fmt.Errorf("connecting to %s (is the daemon running?): %w", socketPath, err)
	}

	serverDone := make(chan error, 1)
	go func() { serverDone <- printFrames(conn, out) }()

	lines := make(chan string)
	var inputErr error
	go func() {
		defer close(lines)

		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
		inputErr = scanner.Err()
	}()

	encoder := json.NewEncoder(conn)
	runErr := func() error {
		if speak {
			if err := encoder.Encode(Frame{Kind: KindSpeak, Text: "on"}); err != nil {
				return fmt.Errorf("enabling speak: %w", err)
			}
		}

		for {
			select {
			case <-ctx.Done():
				return nil
			case err := <-serverDone:
				serverDone <- err // re-arm for the wait below

				return errors.New("daemon closed the connection")
			case line, ok := <-lines:
				if !ok {
					if inputErr != nil {
						return fmt.Errorf("reading input: %w", inputErr)
					}

					return nil
				}
				if strings.TrimSpace(line) == "" {
					continue
				}
				frame := Frame{Kind: KindMessage, Text: line}
				if command, isSpeak := parseSpeakCommand(line); isSpeak {
					if command == nil {
						if _, err := fmt.Fprintln(out, speakUsage); err != nil {
							return fmt.Errorf("writing output: %w", err)
						}

						continue
					}
					frame = *command
				}
				if err := encoder.Encode(frame); err != nil {
					return fmt.Errorf("sending %s: %w", frame.Kind, err)
				}
			}
		}
	}()

	// Closing the connection ends printFrames, so no write to out outlives this call.
	closeErr := conn.Close()
	<-serverDone

	if runErr != nil {
		return runErr
	}
	if closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
		return fmt.Errorf("closing connection: %w", closeErr)
	}

	return nil
}

// printFrames renders frames from r on out until r ends.
func printFrames(r io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)

	for scanner.Scan() {
		var frame Frame
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			return fmt.Errorf("decoding frame: %w", err)
		}

		var text string
		switch frame.Kind {
		case KindReply:
			text = "agent> " + frame.Text
		case KindVoice:
			text = "[voice] you: " + frame.User + "\n[voice] agent: " + frame.Text
		case KindError:
			text = "error: " + frame.Text
		case KindNotice:
			text = "* " + frame.Text
		default:
			continue
		}
		if _, err := fmt.Fprintln(out, text); err != nil {
			return fmt.Errorf("writing output: %w", err)
		}
	}

	if err := scanner.Err(); err != nil && !errors.Is(err, net.ErrClosed) {
		return fmt.Errorf("reading from daemon: %w", err)
	}

	return nil
}
