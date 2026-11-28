package vad

import (
	"log/slog"
	"math"
)

type Detector struct {
	threshold      float64
	thresholdRatio float64
	minSilenceMs   float64

	noiseFloor      float64
	learningFrames  int
	framesProcessed int
	isLearning      bool

	minSpeechFrames int
	maxWaitMs       float64
	maxSpeechMs     float64

	// The limits are in milliseconds of audio, measured from the bytes received, because the
	// device sends 600-byte chunks (18.75 ms) and counting frames as 32 ms made every limit
	// about 40% too short.
	speechRun   int
	waitMs      float64
	speechMs    float64
	silentMs    float64
	wasSpeaking bool
	speechEnded bool

	audioMs   float64
	endReason string
}

const (
	bytesPerMs = 32 // 16 kHz, 16-bit, mono

	// noiseFloorFall is how fast the noise floor follows quieter frames before speech starts, so a
	// loud start does not set it for the whole turn.
	noiseFloorFall = 0.2
	minThreshold   = 50
)

type Option func(*Detector)

func WithThresholdRatio(ratio float64) Option {
	return func(d *Detector) {
		d.thresholdRatio = ratio
	}
}

// WithMinSilenceMs sets how long a pause ends the turn.
func WithMinSilenceMs(ms int) Option {
	return func(d *Detector) {
		d.minSilenceMs = float64(max(ms, 1))
	}
}

func WithLearningFrames(frames int) Option {
	return func(d *Detector) {
		d.learningFrames = frames
	}
}

// WithMinSpeechFrames sets how many consecutive loud frames confirm speech.
func WithMinSpeechFrames(frames int) Option {
	return func(d *Detector) {
		d.minSpeechFrames = max(frames, 1)
	}
}

// WithMaxWaitMs sets how long to wait for speech to start before giving up.
func WithMaxWaitMs(ms int) Option {
	return func(d *Detector) {
		d.maxWaitMs = float64(max(ms, 1))
	}
}

// WithMaxSpeechMs sets the longest utterance before speech is force-ended.
func WithMaxSpeechMs(ms int) Option {
	return func(d *Detector) {
		d.maxSpeechMs = float64(max(ms, 1))
	}
}

func NewDetector(options ...Option) *Detector {
	d := &Detector{
		threshold:       0,
		thresholdRatio:  2.5,
		minSilenceMs:    1000,
		learningFrames:  16,
		minSpeechFrames: 3,
		maxWaitMs:       8000,
		maxSpeechMs:     20000,
		noiseFloor:      0,
		isLearning:      true,
	}

	for _, opt := range options {
		opt(d)
	}

	return d
}

func (d *Detector) ProcessAudio(audioData []byte) (isSpeaking bool, silenceEnded bool) {
	rms := calculateRMS(audioData)

	frameMs := float64(len(audioData)) / bytesPerMs

	d.framesProcessed++
	d.audioMs += frameMs

	if d.isLearning {
		if d.framesProcessed == 1 {
			d.noiseFloor = rms
		} else {
			minNoise := d.noiseFloor
			if rms < minNoise {
				minNoise = rms
			}
			d.noiseFloor = d.noiseFloor*0.95 + minNoise*0.05
		}

		if d.framesProcessed >= d.learningFrames {
			d.isLearning = false
			d.threshold = d.noiseFloor * d.thresholdRatio
			if d.threshold < minThreshold {
				d.threshold = minThreshold
			}
		}

		return true, false
	}

	if !d.wasSpeaking && rms < d.noiseFloor {
		d.noiseFloor += (rms - d.noiseFloor) * noiseFloorFall
		d.threshold = max(d.noiseFloor*d.thresholdRatio, minThreshold)
	}

	graduallyUpdateNoiseFloor := d.framesProcessed % 100
	if graduallyUpdateNoiseFloor == 0 && rms < d.noiseFloor*1.5 {
		minNoise := d.noiseFloor
		if rms < minNoise {
			minNoise = rms
		}
		d.noiseFloor = d.noiseFloor*0.99 + minNoise*0.01
		d.threshold = max(d.noiseFloor*d.thresholdRatio, minThreshold)
	}

	isLoud := rms >= d.threshold

	if !d.wasSpeaking {
		return d.waitForSpeech(isLoud, frameMs)
	}

	d.speechMs += frameMs
	if isLoud {
		d.silentMs = 0
	} else {
		d.silentMs += frameMs
	}

	if d.silentMs >= d.minSilenceMs {
		d.end("silence")

		return false, true
	}

	if d.speechMs >= d.maxSpeechMs {
		d.end("max_speech")

		return false, true
	}

	return true, false
}

func (d *Detector) waitForSpeech(isLoud bool, frameMs float64) (isSpeaking bool, silenceEnded bool) {
	d.waitMs += frameMs

	if isLoud {
		d.speechRun++
	} else {
		d.speechRun = 0
	}

	if d.speechRun >= d.minSpeechFrames {
		d.wasSpeaking = true
		d.silentMs = 0
		d.speechMs = float64(d.speechRun) * frameMs

		return true, false
	}

	if d.waitMs >= d.maxWaitMs {
		d.end("no_speech")

		return false, true
	}

	return false, false
}

// end records why the turn ended and logs it once, with sizes and levels only.
func (d *Detector) end(reason string) {
	d.speechEnded = true
	d.endReason = reason

	slog.Info("vad ended",
		"reason", reason,
		"audio_ms", int(d.audioMs),
		"speech_ms", int(d.speechMs),
		"silent_ms", int(d.silentMs),
		"noise_floor", int(d.noiseFloor),
		"threshold", int(d.threshold),
	)
}

// EndReason is why the turn ended: "silence", "max_speech" or "no_speech", or empty while it has not.
func (d *Detector) EndReason() string {
	return d.endReason
}

func (d *Detector) Reset() {
	d.audioMs = 0
	d.endReason = ""
	d.silentMs = 0
	d.speechRun = 0
	d.waitMs = 0
	d.speechMs = 0
	d.wasSpeaking = false
	d.speechEnded = false
	d.framesProcessed = 0
	d.isLearning = true
	d.noiseFloor = 0
	d.threshold = 0
}

func (d *Detector) SpeechEnded() bool {
	if d.speechEnded {
		d.speechEnded = false
		return true
	}
	return false
}

func (d *Detector) Threshold() float64 {
	return d.threshold
}

func (d *Detector) NoiseFloor() float64 {
	return d.noiseFloor
}

func (d *Detector) IsLearning() bool {
	return d.isLearning
}

func calculateRMS(audioData []byte) float64 {
	if len(audioData) == 0 {
		return 0
	}

	samples := make([]int16, len(audioData)/2)
	for i := range samples {
		samples[i] = int16(audioData[2*i]) | int16(audioData[2*i+1])<<8
	}

	if len(samples) == 0 {
		return 0
	}

	var sum float64
	for _, s := range samples {
		sum += float64(s) * float64(s)
	}

	return math.Sqrt(sum / float64(len(samples)))
}
