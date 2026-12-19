package http

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServer_AudioRoute(t *testing.T) {
	root := t.TempDir()
	storage := filepath.Join(root, "tts")
	if err := os.Mkdir(storage, 0o700); err != nil {
		t.Fatal(err)
	}

	wav := []byte("RIFF-test-wav")
	wavPath := filepath.Join(storage, "reply.wav")
	if err := os.WriteFile(wavPath, wav, 0o600); err != nil {
		t.Fatal(err)
	}

	secret := []byte("not for the device")
	if err := os.WriteFile(filepath.Join(root, "secret.txt"), secret, 0o600); err != nil {
		t.Fatal(err)
	}

	s := NewServer("127.0.0.1", 8080)
	url, cleanup, err := s.ServeWAV(wavPath)
	if err != nil {
		t.Fatalf("ServeWAV: %v", err)
	}
	t.Cleanup(cleanup)

	if !strings.HasSuffix(url, "/api/tts/audio/reply.wav") {
		t.Errorf("ServeWAV url = %q, want it to end in /api/tts/audio/reply.wav", url)
	}

	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantBody   []byte
	}{
		{"served_name", "/api/tts/audio/reply.wav", http.StatusOK, wav},
		{"unknown_name", "/api/tts/audio/other.wav", http.StatusNotFound, nil},
		{"dot_dot_path", "/api/tts/audio/../../secret.txt", 0, nil},
		{"encoded_dot_dot_path", "/api/tts/audio/..%2f..%2fsecret.txt", 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			s.newMux().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tt.path, nil))

			body := recorder.Body.Bytes()
			if bytes.Contains(body, secret) {
				t.Fatalf("%s served a file outside the served set", tt.path)
			}
			if tt.wantStatus == 0 {
				if recorder.Code == http.StatusOK {
					t.Errorf("%s status = 200, want an error status", tt.path)
				}

				return
			}
			if recorder.Code != tt.wantStatus {
				t.Errorf("%s status = %d, want %d", tt.path, recorder.Code, tt.wantStatus)
			}
			if tt.wantBody != nil && !bytes.Equal(body, tt.wantBody) {
				t.Errorf("%s body = %q, want %q", tt.path, body, tt.wantBody)
			}
		})
	}
}

func TestServer_ServesNoControlRoutes(t *testing.T) {
	s := NewServer("127.0.0.1", 8080)

	for _, path := range []string{
		"/api/status", "/api/tts", "/api/listen", "/api/lights",
		"/api/volume", "/api/volume/up", "/api/volume/down",
	} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			recorder := httptest.NewRecorder()
			s.newMux().ServeHTTP(recorder, httptest.NewRequest(method, path, strings.NewReader("{}")))

			if recorder.Code != http.StatusNotFound {
				t.Errorf("%s %s status = %d, want 404", method, path, recorder.Code)
			}
		}
	}
}
