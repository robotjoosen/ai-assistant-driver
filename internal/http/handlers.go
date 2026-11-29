package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"github.com/robotjoosen/ai-assistant-driver/internal/controller"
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

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeProblem(w, http.StatusMethodNotAllowed, "Method Not Allowed", "GET method is required")
		return
	}

	ctrl := s.controller
	if ctrl == nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", "Controller not configured")
		return
	}

	status := map[string]string{
		"phase":        ctrl.CurrentPhase().String(),
		"transcript":   ctrl.CurrentTranscript(),
		"llm_response": ctrl.CurrentLLMResponse(),
	}

	s.writeJSON(w, status)
}

func (s *Server) handleTTS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProblem(w, http.StatusMethodNotAllowed, "Method Not Allowed", "POST method is required")
		return
	}

	ctrl := s.controller
	if ctrl == nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", "Controller not configured")
		return
	}

	phase := ctrl.CurrentPhase()
	if phase != controller.PhaseIdle && phase != controller.PhaseReply {
		writeProblem(w, http.StatusConflict, "Phase Conflict",
			fmt.Sprintf("Cannot trigger TTS in %s phase", phase),
			map[string]any{"currentPhase": phase.String(), "allowedPhases": []string{"idle", "reply"}})
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Failed to read request body")
		return
	}

	var req TTSRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Invalid JSON")
		return
	}

	if req.Text == "" {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Text is required")
		return
	}

	if err := ctrl.TriggerTTS(req.Text); err != nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", fmt.Sprintf("TTS failed: %v", err))
		return
	}

	s.writeJSON(w, SuccessResponse{Success: true, Message: "TTS queued"})
}

func (s *Server) handleListen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProblem(w, http.StatusMethodNotAllowed, "Method Not Allowed", "POST method is required")
		return
	}

	ctrl := s.controller
	if ctrl == nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", "Controller not configured")
		return
	}

	phase := ctrl.CurrentPhase()
	if phase != controller.PhaseIdle {
		writeProblem(w, http.StatusConflict, "Phase Conflict",
			fmt.Sprintf("Cannot start listening in %s phase", phase),
			map[string]any{"currentPhase": phase.String(), "allowedPhases": []string{"idle"}})
		return
	}

	if err := ctrl.TriggerListening(); err != nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", fmt.Sprintf("Failed to start listening: %v", err))
		return
	}

	s.writeJSON(w, SuccessResponse{Success: true, Message: "Listening activated"})
}

func (s *Server) handleLights(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProblem(w, http.StatusMethodNotAllowed, "Method Not Allowed", "POST method is required")
		return
	}

	ctrl := s.controller
	if ctrl == nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", "Controller not configured")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Failed to read request body")
		return
	}

	var req LightRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Invalid JSON")
		return
	}

	if req.Action != "on" && req.Action != "off" {
		writeProblem(w, http.StatusBadRequest, "Bad Request", `Action must be "on" or "off"`)
		return
	}

	settings := controller.LightSettings{On: req.Action == "on"}

	if req.Brightness != 0 {
		brightness := float32(req.Brightness) / 100
		settings.Brightness = &brightness
	}

	if req.Color != (ColorJSON{}) {
		settings.Color = &controller.RGB{R: req.Color.R, G: req.Color.G, B: req.Color.B}
	}

	phase := controller.LightPhase(req.Phase)
	if phase == "" {
		phase = controller.LightIdle
	}

	if err := ctrl.SetLight(phase, settings); err != nil {
		status, title := http.StatusInternalServerError, "Internal Server Error"
		if errors.Is(err, controller.ErrInvalidLight) {
			status, title = http.StatusBadRequest, "Bad Request"
		}

		writeProblem(w, status, title, fmt.Sprintf("Light control failed: %v", err))

		return
	}

	s.writeJSON(w, SuccessResponse{Success: true, Message: fmt.Sprintf("Light %s", req.Action)})
}

func (s *Server) handleVolume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProblem(w, http.StatusMethodNotAllowed, "Method Not Allowed", "POST method is required")
		return
	}

	ctrl := s.controller
	if ctrl == nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", "Controller not configured")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Failed to read request body")
		return
	}

	var req VolumeRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Invalid JSON")
		return
	}

	if req.Level < 0 || req.Level > 1 {
		writeProblem(w, http.StatusBadRequest, "Bad Request", "Level must be between 0.0 and 1.0")
		return
	}

	if err := ctrl.SetVolume(req.Level); err != nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", fmt.Sprintf("Volume set failed: %v", err))
		return
	}

	s.writeJSON(w, SuccessResponse{Success: true, Message: fmt.Sprintf("Volume set to %d%%", int(req.Level*100))})
}

func (s *Server) handleVolumeUp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProblem(w, http.StatusMethodNotAllowed, "Method Not Allowed", "POST method is required")
		return
	}

	ctrl := s.controller
	if ctrl == nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", "Controller not configured")
		return
	}

	if err := ctrl.IncreaseVolume(); err != nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", fmt.Sprintf("Volume up failed: %v", err))
		return
	}

	s.writeJSON(w, SuccessResponse{Success: true, Message: "Volume up"})
}

func (s *Server) handleVolumeDown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProblem(w, http.StatusMethodNotAllowed, "Method Not Allowed", "POST method is required")
		return
	}

	ctrl := s.controller
	if ctrl == nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", "Controller not configured")
		return
	}

	if err := ctrl.DecreaseVolume(); err != nil {
		writeProblem(w, http.StatusInternalServerError, "Internal Server Error", fmt.Sprintf("Volume down failed: %v", err))
		return
	}

	s.writeJSON(w, SuccessResponse{Success: true, Message: "Volume down"})
}

func (s *Server) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("failed to encode JSON response", "error", err)
	}
}
