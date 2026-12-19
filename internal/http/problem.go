package http

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// ProblemResponse is an RFC 9457 problem detail.
type ProblemResponse struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
}

func writeProblem(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(ProblemResponse{Title: title, Status: status, Detail: detail}); err != nil {
		slog.Error("failed to encode problem response", "error", err)
	}
}
