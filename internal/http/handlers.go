package http

import (
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"
)

func (s *Server) handleAudio(w http.ResponseWriter, r *http.Request) {
	filename := filepath.Base(r.URL.Path)

	s.mu.RLock()
	filePath, exists := s.files[filename]
	s.mu.RUnlock()

	if !exists {
		writeProblem(w, http.StatusNotFound, "Not Found", "Audio file not found")
		return
	}

	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%s", filename))

	// The line is written when the download ends; its time minus duration_ms is when the device asked.
	started := time.Now()
	http.ServeFile(w, r, filePath)
	slog.Info("audio fetched by device", "duration_ms", time.Since(started).Milliseconds())
}
