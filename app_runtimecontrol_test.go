//go:build windows

package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"havenamp/internal/runtimecontrol"
)

func TestAppValidateNginxConfigNonBlocking(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))
	app.nginxValidateFn = func(ctx context.Context, s appSnapshot) (runtimecontrol.NginxValidationResult, error) {
		return runtimecontrol.NginxValidationResult{
			Valid:  true,
			Output: "nginx: configuration file ok",
		}, nil
	}

	app.opMu.Lock()
	released := make(chan struct{})
	go func() {
		time.Sleep(120 * time.Millisecond)
		app.opMu.Unlock()
		close(released)
	}()

	start := time.Now()
	res, err := app.ValidateNginxConfig()
	elapsed := time.Since(start)
	<-released

	if err != nil {
		t.Fatalf("ValidateNginxConfig gagal: %v", err)
	}
	if !res.Valid || elapsed >= 50*time.Millisecond {
		t.Fatalf("ValidateNginxConfig tidak sesuai atau terblokir opMu: res=%+v elapsed=%v", res, elapsed)
	}
}
