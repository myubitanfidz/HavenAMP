//go:build windows

package main

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"havenamp/internal/diagnostics"
)

func TestAppRunDiagnosticsNonBlockingAndOrder(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))
	app.diagEngineFn = func(s appSnapshot) *diagnostics.Engine {
		return diagnostics.NewEngine(diagnostics.Deps{
			Probes: map[diagnostics.CheckID]diagnostics.ProbeFunc{
				diagnostics.CheckIDNTFSACL: func(ctx context.Context) (diagnostics.CheckItem, error) {
					return diagnostics.CheckItem{Status: diagnostics.StatusHealthy}, nil
				},
				diagnostics.CheckIDSSLRootCA: func(ctx context.Context) (diagnostics.CheckItem, error) {
					return diagnostics.CheckItem{Status: diagnostics.StatusHealthy}, nil
				},
				diagnostics.CheckIDPortConflicts: func(ctx context.Context) (diagnostics.CheckItem, error) {
					return diagnostics.CheckItem{Status: diagnostics.StatusHealthy}, nil
				},
				diagnostics.CheckIDHostsHelper: func(ctx context.Context) (diagnostics.CheckItem, error) {
					return diagnostics.CheckItem{Status: diagnostics.StatusHealthy}, nil
				},
			},
		})
	}

	app.opMu.Lock()
	lockedDone := make(chan struct{})
	go func() {
		time.Sleep(150 * time.Millisecond)
		app.opMu.Unlock()
		close(lockedDone)
	}()

	start := time.Now()
	report, err := app.RunDiagnostics()
	elapsed := time.Since(start)
	<-lockedDone

	if err != nil {
		t.Fatalf("RunDiagnostics gagal: %v", err)
	}
	if elapsed >= 50*time.Millisecond {
		t.Fatalf("RunDiagnostics terblokir opMu terlalu lama: %v", elapsed)
	}
	if len(report.Items) != 4 || report.OverallStatus != diagnostics.StatusHealthy {
		t.Fatalf("laporan RunDiagnostics tidak sesuai: %+v", report)
	}
}

func TestAppRunDiagnosticSelfHealMutexAndUAC(t *testing.T) {
	app := newAppWithRuntimeRoot(filepath.Join(t.TempDir(), "runtime"))

	if _, err := app.RunDiagnosticSelfHeal("../evil"); err == nil {
		t.Fatalf("RunDiagnosticSelfHeal seharusnya menolak checkID ilegal")
	}

	started := make(chan struct{})
	release := make(chan struct{})
	healed := false

	app.diagEngineFn = func(s appSnapshot) *diagnostics.Engine {
		return diagnostics.NewEngine(diagnostics.Deps{
			Probes: map[diagnostics.CheckID]diagnostics.ProbeFunc{
				diagnostics.CheckIDPortConflicts: func(ctx context.Context) (diagnostics.CheckItem, error) {
					if healed {
						return diagnostics.CheckItem{Status: diagnostics.StatusHealthy}, nil
					}
					return diagnostics.CheckItem{Status: diagnostics.StatusCritical, CanSelfHeal: true}, nil
				},
				diagnostics.CheckIDNTFSACL: func(ctx context.Context) (diagnostics.CheckItem, error) {
					return diagnostics.CheckItem{Status: diagnostics.StatusCritical, CanSelfHeal: true}, nil
				},
			},
			Healers: map[diagnostics.CheckID]diagnostics.HealFunc{
				diagnostics.CheckIDPortConflicts: func(ctx context.Context) (string, error) {
					close(started)
					<-release
					healed = true
					return "Port dipindahkan", nil
				},
				diagnostics.CheckIDNTFSACL: func(ctx context.Context) (string, error) {
					return "", syscall.Errno(1223)
				},
			},
		})
	}

	firstDone := make(chan struct {
		res diagnostics.HealResult
		err error
	}, 1)
	go func() {
		res, err := app.RunDiagnosticSelfHeal(string(diagnostics.CheckIDPortConflicts))
		firstDone <- struct {
			res diagnostics.HealResult
			err error
		}{res: res, err: err}
	}()

	<-started
	if _, err := app.RunDiagnosticSelfHeal(string(diagnostics.CheckIDPortConflicts)); err == nil || !strings.Contains(err.Error(), "sedang berjalan") {
		close(release)
		t.Fatalf("panggilan RunDiagnosticSelfHeal serentak seharusnya ditolak TryLock, dapat: %v", err)
	}

	close(release)
	first := <-firstDone
	if first.err != nil || !first.res.Healed || first.res.Recheck.Status != diagnostics.StatusHealthy {
		t.Fatalf("hasil RunDiagnosticSelfHeal pertama tidak sesuai: %+v (%v)", first.res, first.err)
	}

	uacRes, err := app.RunDiagnosticSelfHeal(string(diagnostics.CheckIDNTFSACL))
	if err != nil {
		t.Fatalf("RunDiagnosticSelfHeal pembatalan UAC tidak boleh error: %v", err)
	}
	if uacRes.Healed || !strings.Contains(strings.ToLower(uacRes.Message), "uac") {
		t.Fatalf("hasil pembatalan UAC tidak sesuai: %+v", uacRes)
	}
}

func BenchmarkRunDiagnostics(b *testing.B) {
	runtimeRoot := filepath.Join(b.TempDir(), "runtime")
	app := newAppWithRuntimeRoot(runtimeRoot)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := app.RunDiagnostics(); err != nil {
			b.Fatalf("RunDiagnostics: %v", err)
		}
	}
}
