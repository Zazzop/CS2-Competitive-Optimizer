package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// These tests start real (harmless) Windows programs.

func TestRunStopsAStuckProgram(t *testing.T) {
	start := time.Now()
	ctx := WithTimeout(context.Background(), 700*time.Millisecond)
	_, err := ExecRunner{Timeout: time.Hour}.Run(ctx, "ping.exe", "-n", "60", "127.0.0.1")
	if !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), "no answer within 700ms") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("took %s", d)
	}
}

// A program that starts another one and exits: the child keeps the output pipe
// open, which used to block Run until the child ended.
func TestRunDoesNotWaitForGrandchildren(t *testing.T) {
	start := time.Now()
	out, err := ExecRunner{Timeout: time.Minute}.Run(context.Background(), "cmd.exe", "/c", "echo done& start /b ping.exe -n 40 127.0.0.1")
	if err != nil || !strings.Contains(string(out), "done") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if d := time.Since(start); d > waitDelay+20*time.Second {
		t.Errorf("waited %s for a grandchild", d)
	}
}

func TestRunReportsCancelAsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := ExecRunner{Timeout: time.Minute}.Run(ctx, "ping.exe", "-n", "60", "127.0.0.1")
	if err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("Ctrl+C was reported as: %v", err)
	}
}
