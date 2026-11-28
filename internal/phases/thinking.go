package phases

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/history"
	"github.com/robotjoosen/ai-assistant-driver/internal/llm"
)

const ErrorResponse = "Sorry, I couldn't process that request."

// MaxToolRounds caps the tool-call rounds per request.
const MaxToolRounds = 8

type ThinkingPhase struct {
	llmClient      llm.Client
	historyManager *history.ConversationManager
	toolExecutor   *llm.ToolExecutor
}

func NewThinkingPhase(llmClient llm.Client, historyManager *history.ConversationManager, toolExecutor *llm.ToolExecutor) *ThinkingPhase {
	return &ThinkingPhase{
		llmClient:      llmClient,
		historyManager: historyManager,
		toolExecutor:   toolExecutor,
	}
}

// Run asks the model for a reply to transcript. The hint, an instruction specific to the
// channel the reply goes to, is prepended to the conversation context.
func (p *ThinkingPhase) Run(ctx context.Context, transcript, hint string) string {
	var conversationContext string
	if p.historyManager != nil {
		conversationContext = p.historyManager.GetContext(transcript)
	}

	if hint != "" {
		if conversationContext == "" {
			conversationContext = hint
		} else {
			conversationContext = hint + "\n\n" + conversationContext
		}
	}

	tools := p.toolExecutor.GetTools()

	callStarted := time.Now()
	response, toolCalls, err := p.llmClient.Chat(ctx, transcript, conversationContext, tools)
	logLLMCall(0, callStarted, response, toolCalls)
	if err != nil {
		slog.Error("failed to get LLM response", "error", err)
		return ErrorResponse
	}

	for round := 0; len(toolCalls) > 0 && len(response) == 0; round++ {
		if round >= MaxToolRounds {
			slog.Warn("tool round limit reached", "max_rounds", MaxToolRounds)
			return ErrorResponse
		}

		slog.Info("tool calls detected", "count", len(toolCalls))

		batchStarted := time.Now()
		results := p.toolExecutor.ExecuteAll(ctx, toolCalls)
		slog.Info("tool batch",
			slog.Int("round", round),
			slog.Int("count", len(toolCalls)),
			slog.Int64("duration_ms", time.Since(batchStarted).Milliseconds()),
		)

		for _, result := range results {
			slog.Debug("tool result", "call_id", result.CallID, "result", result.Result, "error", result.Error)
		}

		if reply, ok := p.toolExecutor.DirectReply(toolCalls, results); ok {
			slog.Info("speaking the tool result directly", slog.Int("count", len(toolCalls)))

			return reply
		}

		conversationContext = p.buildConversationContextWithToolResults(conversationContext, toolCalls, results)

		callStarted = time.Now()
		response, toolCalls, err = p.llmClient.Chat(ctx, "", conversationContext, tools)
		logLLMCall(round+1, callStarted, response, toolCalls)
		if err != nil {
			slog.Error("failed to get LLM response after tool execution", "error", err)
			return ErrorResponse
		}
	}

	slog.Info("thinking phase completed",
		slog.Int("response_length", len(response)),
	)

	return response
}

// logLLMCall logs sizes only, never the text itself.
func logLLMCall(round int, started time.Time, response string, toolCalls []llm.ToolCall) {
	slog.Info("llm call",
		slog.Int("round", round),
		slog.Int64("duration_ms", time.Since(started).Milliseconds()),
		slog.Int("tool_calls", len(toolCalls)),
		slog.Bool("has_text", response != ""),
	)
}

func (p *ThinkingPhase) buildConversationContextWithToolResults(
	conversationContext string,
	calls []llm.ToolCall,
	results []llm.ToolResult,
) string {
	var contextWithResults string

	if conversationContext != "" {
		contextWithResults = conversationContext + "\n\n"
	}

	for i, call := range calls {
		var result string
		if i < len(results) {
			if results[i].Error != nil {
				result = "Error: " + results[i].Error.Error()
			} else {
				result = results[i].Result
			}
		}
		contextWithResults += toolResultMessage(call.Name, call.Arguments, result)
	}

	return contextWithResults
}

func toolResultMessage(toolName string, args map[string]any, result string) string {
	argsStr := ""
	for k, v := range args {
		if argsStr != "" {
			argsStr += ", "
		}
		argsStr += fmt.Sprintf("%s=%v", k, v)
	}

	return fmt.Sprintf("Tool %s(%s) returned: %s\n", toolName, argsStr, result)
}
