package vad

import (
	"math"
	"testing"
)

func TestDetector_ProcessAudio(t *testing.T) {
	tests := []struct {
		name             string
		audioData        []byte
		thresholdRatio   float64
		wantSpeaking     bool
		wantSilenceEnded bool
		setupSpeaking    bool
	}{
		{
			name:             "loud audio - speaking",
			audioData:        generateSineWave(440, 16000, 1024, 16000),
			thresholdRatio:   2.5,
			wantSpeaking:     true,
			wantSilenceEnded: false,
			setupSpeaking:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewDetector(
				WithThresholdRatio(tt.thresholdRatio),
				WithLearningFrames(2),
			)

			isSpeaking, silenceEnded := d.ProcessAudio(tt.audioData)
			isSpeaking, silenceEnded = d.ProcessAudio(tt.audioData)

			if isSpeaking != tt.wantSpeaking {
				t.Errorf("ProcessAudio() isSpeaking = %v, want %v", isSpeaking, tt.wantSpeaking)
			}
			if silenceEnded != tt.wantSilenceEnded {
				t.Errorf("ProcessAudio() silenceEnded = %v, want %v", silenceEnded, tt.wantSilenceEnded)
			}
		})
	}
}

func TestDetector_LearningPhase(t *testing.T) {
	d := NewDetector(
		WithThresholdRatio(2.0),
		WithLearningFrames(5),
	)

	audio := generateSineWave(440, 16000, 1024, 16000)

	for i := 0; i < 5; i++ {
		if d.IsLearning() {
			d.ProcessAudio(audio)
		}
	}

	if d.IsLearning() {
		t.Errorf("Expected learning phase to end after 5 frames")
	}

	if d.Threshold() <= 0 {
		t.Errorf("Expected threshold to be set after learning phase")
	}

	if d.NoiseFloor() <= 0 {
		t.Errorf("Expected noise floor to be set after learning phase")
	}
}

func TestDetector_Reset(t *testing.T) {
	d := NewDetector(WithThresholdRatio(2.5))
	d.wasSpeaking = true
	d.silentFrames = 100
	d.speechEnded = true
	d.framesProcessed = 50
	d.speechRun = 2
	d.waitFrames = 10
	d.speechFrames = 20

	d.Reset()

	if d.speechRun != 0 || d.waitFrames != 0 || d.speechFrames != 0 {
		t.Errorf("Reset() left speech state: run=%d wait=%d speech=%d", d.speechRun, d.waitFrames, d.speechFrames)
	}

	if d.wasSpeaking != false {
		t.Errorf("Reset() wasSpeaking = %v, want false", d.wasSpeaking)
	}
	if d.silentFrames != 0 {
		t.Errorf("Reset() silentFrames = %v, want 0", d.silentFrames)
	}
	if d.speechEnded != false {
		t.Errorf("Reset() speechEnded = %v, want false", d.speechEnded)
	}
	if d.framesProcessed != 0 {
		t.Errorf("Reset() framesProcessed = %v, want 0", d.framesProcessed)
	}
	if !d.IsLearning() {
		t.Errorf("Reset() IsLearning = %v, want true", d.IsLearning())
	}
}

func TestDetector_SpeechEndedClearedAfterCheck(t *testing.T) {
	d := NewDetector(
		WithThresholdRatio(2.5),
		WithLearningFrames(2),
		WithMinSilenceMs(64),
	)

	silentAudio := generateSilentAudio(1024)

	d.ProcessAudio(silentAudio)
	d.ProcessAudio(silentAudio)
	d.ProcessAudio(silentAudio)

	_ = d.SpeechEnded()
	if d.SpeechEnded() {
		t.Errorf("Expected SpeechEnded() to return false after first call")
	}
}

func TestCalculateRMS_Silent(t *testing.T) {
	audio := generateSilentAudio(1024)
	rms := calculateRMS(audio)

	if rms != 0 {
		t.Errorf("calculateRMS() for silent audio = %v, want 0", rms)
	}
}

func TestCalculateRMS_Loud(t *testing.T) {
	audio := generateSineWave(440, 16000, 1024, 16000)
	rms := calculateRMS(audio)

	if rms < 1000 {
		t.Errorf("calculateRMS() for loud audio = %v, want > 1000", rms)
	}
}

const testFrameSamples = 512

func constantFrame(amplitude int16) []byte {
	frame := make([]byte, testFrameSamples*2)
	for i := range testFrameSamples {
		frame[2*i] = byte(uint16(amplitude))
		frame[2*i+1] = byte(uint16(amplitude) >> 8)
	}
	return frame
}

func newLearnedDetector(t *testing.T, options ...Option) *Detector {
	t.Helper()
	d := NewDetector(append([]Option{WithLearningFrames(4), WithMinSilenceMs(128)}, options...)...)
	for range 4 {
		d.ProcessAudio(constantFrame(0))
	}
	if d.IsLearning() {
		t.Fatal("detector still learning")
	}
	return d
}

func feed(d *Detector, amplitude int16, frames int) int {
	frame := constantFrame(amplitude)
	for i := 1; i <= frames; i++ {
		if _, ended := d.ProcessAudio(frame); ended {
			return i
		}
	}
	return 0
}

func TestDetector_NoEndOfSpeechWithoutSpeech(t *testing.T) {
	d := newLearnedDetector(t)

	if got := feed(d, 0, 100); got != 0 {
		t.Fatalf("speech ended at frame %d without any speech", got)
	}
	if d.SpeechEnded() {
		t.Error("SpeechEnded() = true without any speech")
	}
}

func TestDetector_EndsAfterSpeechThenSilence(t *testing.T) {
	d := newLearnedDetector(t)

	if got := feed(d, 1000, 5); got != 0 {
		t.Fatalf("speech ended at frame %d during speech", got)
	}
	if got := feed(d, 0, 10); got != 4 {
		t.Fatalf("speech ended at silent frame %d, want 4", got)
	}
	if !d.SpeechEnded() {
		t.Error("SpeechEnded() = false after end of speech")
	}
}

func TestDetector_SingleLoudFrameIsNotSpeech(t *testing.T) {
	tests := []struct {
		name string
		loud []int
	}{
		{"isolated_single_frames", []int{1, 1, 1, 1, 1}},
		{"pairs_below_minimum", []int{2, 2, 2, 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newLearnedDetector(t)
			for _, run := range tt.loud {
				if got := feed(d, 1000, run); got != 0 {
					t.Fatalf("ended during loud run at %d", got)
				}
				if got := feed(d, 0, 1); got != 0 {
					t.Fatalf("ended after one silent frame at %d", got)
				}
			}
			if got := feed(d, 0, 20); got != 0 {
				t.Errorf("speech ended at frame %d, but only sub-minimum bursts were heard", got)
			}
		})
	}
}

func TestDetector_NoSpeechTimeoutEndsListening(t *testing.T) {
	d := newLearnedDetector(t, WithMaxWaitMs(1000))

	if got := feed(d, 0, 100); got != 31 {
		t.Fatalf("no-speech timeout fired at frame %d, want 31", got)
	}
}

func TestDetector_MaxUtteranceEndsListening(t *testing.T) {
	d := newLearnedDetector(t, WithMaxSpeechMs(640))

	got := feed(d, 1000, 100)
	if got == 0 {
		t.Fatal("continuous speech never ended")
	}
	if got < 20 || got > 23 {
		t.Errorf("max utterance fired at frame %d, want about 20-23", got)
	}
}

func TestDetector_ResetClearsSpeechState(t *testing.T) {
	d := newLearnedDetector(t)
	feed(d, 1000, 5)
	if got := feed(d, 0, 10); got == 0 {
		t.Fatal("setup: speech should have ended")
	}

	d.Reset()
	for range 4 {
		d.ProcessAudio(constantFrame(0))
	}

	if got := feed(d, 0, 100); got != 0 {
		t.Errorf("after Reset, silence ended speech at frame %d without new speech", got)
	}
}

func generateSilentAudio(numSamples int) []byte {
	audio := make([]byte, numSamples*2)
	for i := range numSamples {
		audio[2*i] = 0
		audio[2*i+1] = 0
	}
	return audio
}

func generateSineWave(frequency int, sampleRate int, numSamples int, amplitude int) []byte {
	audio := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		sample := amplitude * int(math.Sin(2*math.Pi*float64(frequency)*float64(i)/float64(sampleRate)))
		audio[2*i] = byte(sample & 0xFF)
		audio[2*i+1] = byte((sample >> 8) & 0xFF)
	}
	return audio
}
