package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

const bufferSize = 10

const (
	// MaxFacts bounds the remembered facts, which go into every prompt.
	MaxFacts = 50
	// MaxFactLength bounds one fact, in bytes.
	MaxFactLength = 500
)

var (
	ErrFactEmpty    = errors.New("fact is empty")
	ErrFactTooLong  = fmt.Errorf("fact is longer than %d characters", MaxFactLength)
	ErrMemoryFull   = fmt.Errorf("memory holds %d facts already; forget one first", MaxFacts)
	ErrFactNotFound = errors.New("no fact with that id")
)

// Fact is something the assistant was asked to remember. Unlike the summary it is kept as
// written until it is forgotten.
type Fact struct {
	ID        int       `json:"id"`
	Text      string    `json:"text"`
	Origin    string    `json:"origin,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

type Message struct {
	Transcript string    `json:"transcript"`
	Response   string    `json:"response"`
	Timestamp  time.Time `json:"timestamp"`
	// Origin is the channel that produced the message: "voice" or "ssh:<session>".
	Origin string `json:"origin,omitempty"`
}

type Storage struct {
	Summary           string    `json:"summary"`
	Messages          []Message `json:"messages"`
	TotalMessageCount int64     `json:"totalMessageCount"`
	Facts             []Fact    `json:"facts,omitempty"`
	NextFactID        int       `json:"nextFactId,omitempty"`
}

type ConversationManager struct {
	saveMu      sync.Mutex
	mu          sync.RWMutex
	buffer      []Message
	summary     string
	totalCount  int64
	facts       []Fact
	nextFactID  int
	storagePath string
	aiClient    llm.Client
}

const summarizationPromptTemplate = `Summarize this conversation concisely, preserving key information, preferences, and important details.
Focus on facts the assistant should remember for future interactions. Keep it brief - 2-4 sentences.

Previous summary (if any):
%s

Recent conversation:
%s

Provide a concise summary:`

func NewConversationManager(storagePath string, aiClient llm.Client) (*ConversationManager, error) {
	mgr := &ConversationManager{
		buffer:      make([]Message, 0, bufferSize),
		storagePath: storagePath,
		aiClient:    aiClient,
	}

	if err := mgr.load(); err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("failed to load conversation history, starting fresh", "error", err)
		}
	}

	slog.Info("conversation manager initialized", "total_messages", mgr.totalCount, "has_summary", mgr.summary != "")

	return mgr, nil
}

// AddMessageFrom records an exchange and the channel it came from.
func (m *ConversationManager) AddMessageFrom(origin, transcript, response string) {
	m.mu.Lock()

	msg := Message{
		Origin:     origin,
		Transcript: transcript,
		Response:   response,
		Timestamp:  time.Now().UTC(),
	}

	m.buffer = append(m.buffer, msg)
	if len(m.buffer) > bufferSize {
		m.buffer = m.buffer[1:]
	}

	m.totalCount++
	triggerSummarize := m.totalCount%10 == 0 && m.aiClient != nil

	m.mu.Unlock()

	if err := m.save(); err != nil {
		slog.Error("failed to save conversation history", "error", err)
	}

	if triggerSummarize {
		go m.summarize()
	}
}

// Remember stores a fact and returns it with its id.
func (m *ConversationManager) Remember(origin, text string) (Fact, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return Fact{}, ErrFactEmpty
	case len(text) > MaxFactLength:
		return Fact{}, ErrFactTooLong
	}

	m.mu.Lock()
	if len(m.facts) >= MaxFacts {
		m.mu.Unlock()
		return Fact{}, ErrMemoryFull
	}

	m.nextFactID++
	fact := Fact{ID: m.nextFactID, Text: text, Origin: origin, Timestamp: time.Now().UTC()}
	m.facts = append(m.facts, fact)
	m.mu.Unlock()

	if err := m.save(); err != nil {
		return Fact{}, fmt.Errorf("saving fact: %w", err)
	}

	return fact, nil
}

// Forget removes the fact with the given id and returns it.
func (m *ConversationManager) Forget(id int) (Fact, error) {
	m.mu.Lock()
	index := slices.IndexFunc(m.facts, func(f Fact) bool { return f.ID == id })
	if index < 0 {
		m.mu.Unlock()
		return Fact{}, ErrFactNotFound
	}

	fact := m.facts[index]
	m.facts = slices.Delete(m.facts, index, index+1)
	m.mu.Unlock()

	if err := m.save(); err != nil {
		return Fact{}, fmt.Errorf("saving after forgetting: %w", err)
	}

	return fact, nil
}

func originLabel(origin string) string {
	switch {
	case origin == "voice":
		return "[voice] "
	case strings.HasPrefix(origin, "ssh"):
		return "[ssh] "
	}

	return ""
}

func formatTurn(number int, msg Message) string {
	return fmt.Sprintf("%d. %sUser: \"%s\"\n   Assistant: \"%s\"\n\n", number, originLabel(msg.Origin), msg.Transcript, msg.Response)
}

func (m *ConversationManager) GetContext(transcript string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.summary == "" && len(m.buffer) == 0 && len(m.facts) == 0 {
		return ""
	}

	var conversation strings.Builder
	for i, msg := range m.buffer {
		conversation.WriteString(formatTurn(i+1, msg))
	}

	context := "## Conversation Context\n\n"

	if len(m.facts) > 0 {
		context += "Remembered facts (kept until forgotten; pass the id to forget to remove one):\n"
		for _, fact := range m.facts {
			context += fmt.Sprintf("- #%d %s%s\n", fact.ID, originLabel(fact.Origin), fact.Text)
		}
		context += "\n"
	}

	if m.summary != "" {
		context += "Previous summary:\n" + m.summary + "\n\n"
	}

	if len(m.buffer) > 0 {
		context += "Recent conversation:\n" + conversation.String()
	}

	context += "---\nCurrent request: " + transcript

	return context
}

func (m *ConversationManager) summarize() {
	m.mu.RLock()
	bufferCopy := make([]Message, len(m.buffer))
	copy(bufferCopy, m.buffer)
	currentSummary := m.summary
	m.mu.RUnlock()

	var conversation string
	for i, msg := range bufferCopy {
		conversation += formatTurn(i+1, msg)
	}

	prompt := fmt.Sprintf(summarizationPromptTemplate, currentSummary, conversation)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	newSummary, _, err := m.aiClient.Chat(ctx, prompt, "", nil)
	if err != nil {
		slog.Warn("failed to generate summary, skipping", "error", err)
		return
	}

	m.mu.Lock()
	m.summary = newSummary
	m.mu.Unlock()

	if err := m.save(); err != nil {
		slog.Error("failed to save summary", "error", err)
	}

	slog.Info("conversation summarized", "summary_length", len(newSummary))
}

func (m *ConversationManager) save() error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()

	m.mu.RLock()
	storage := Storage{
		Summary:           m.summary,
		Messages:          slices.Clone(m.buffer),
		TotalMessageCount: m.totalCount,
		Facts:             slices.Clone(m.facts),
		NextFactID:        m.nextFactID,
	}
	m.mu.RUnlock()

	if err := os.MkdirAll(m.storagePath, 0o700); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	data, err := json.MarshalIndent(storage, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal: %w", err)
	}

	tempPath := filepath.Join(m.storagePath, "conversation_history.tmp")
	if err := os.WriteFile(tempPath, data, 0o600); err != nil {
		return fmt.Errorf("failed to write temp file: %w", err)
	}

	finalPath := filepath.Join(m.storagePath, "conversation_history.json")
	if err := os.Rename(tempPath, finalPath); err != nil {
		return fmt.Errorf("failed to atomic rename: %w", err)
	}

	return nil
}

func (m *ConversationManager) load() error {
	path := filepath.Join(m.storagePath, "conversation_history.json")

	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	var storage Storage
	if err := json.Unmarshal(data, &storage); err != nil {
		return fmt.Errorf("failed to unmarshal: %w", err)
	}

	m.summary = storage.Summary
	m.totalCount = storage.TotalMessageCount
	m.facts = storage.Facts
	m.nextFactID = storage.NextFactID

	startIdx := 0
	if len(storage.Messages) > bufferSize {
		startIdx = len(storage.Messages) - bufferSize
	}
	m.buffer = storage.Messages[startIdx:]

	return nil
}
