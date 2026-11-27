package main

import (
	"errors"
	"flag"
	"testing"
)

func TestParseChatFlags(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantSpeak bool
		wantErr   bool
	}{
		{"no_args", nil, false, false},
		{"speak", []string{"--speak"}, true, false},
		{"speak_single_dash", []string{"-speak"}, true, false},
		{"speak_false", []string{"--speak=false"}, false, false},
		{"unknown_flag", []string{"--loud"}, false, true},
		{"positional_argument", []string{"hello"}, false, true},
		{"speak_with_unknown", []string{"--speak", "--loud"}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			speak, err := parseChatFlags(tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseChatFlags(%v) error = %v, wantErr %v", tt.args, err, tt.wantErr)
			}
			if speak != tt.wantSpeak {
				t.Errorf("parseChatFlags(%v) speak = %v, want %v", tt.args, speak, tt.wantSpeak)
			}
		})
	}
}

func TestParseChatFlags_HelpIsNotAFailure(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantHelp bool
	}{
		{"short", []string{"-h"}, true},
		{"long", []string{"--help"}, true},
		{"unknown_flag", []string{"--loud"}, false},
		{"no_args", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseChatFlags(tt.args)
			if got := errors.Is(err, flag.ErrHelp); got != tt.wantHelp {
				t.Errorf("parseChatFlags(%v) help = %v (err %v), want %v", tt.args, got, err, tt.wantHelp)
			}
		})
	}
}
