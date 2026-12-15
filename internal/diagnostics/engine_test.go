package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestEngineRunAllOrderAndTimeoutIsolation(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	hangRelease := make(chan struct{})
	defer close(hangRelease)

	engine := NewEngine(Deps{
		CheckTimeout: 40 * time.Millisecond,
		Clock:        func() time.Time { return fixedNow },
		Probes: map[CheckID]ProbeFunc{
			CheckIDNTFSACL: func(ctx context.Context) (CheckItem, error) {
				return CheckItem{ID: CheckIDNTFSACL, Status: StatusHealthy, Summary: "ACL aman"}, nil
			},
			CheckIDSSLRootCA: func(ctx context.Context) (CheckItem, error) {
				select {
				case <-ctx.Done():
					return CheckItem{}, ctx.Err()
				case <-hangRelease:
					return CheckItem{ID: CheckIDSSLRootCA, Status: StatusHealthy}, nil
				}
			},
			CheckIDPortConflicts: func(ctx context.Context) (CheckItem, error) {
				return CheckItem{ID: CheckIDPortConflicts, Status: StatusHealthy, Summary: "Port aman"}, nil
			},
			CheckIDHostsHelper: func(ctx context.Context) (CheckItem, error) {
				return CheckItem{ID: CheckIDHostsHelper, Status: StatusHealthy, Summary: "Hosts aman"}, nil
			},
		},
	})

	start := time.Now()
	report := engine.RunAll(context.Background())
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("RunAll took too long despite 40ms per-check timeout: %v", elapsed)
	}

	if report.CheckedAt != "2026-12-15T10:00:00Z" {
		t.Errorf("CheckedAt = %q, want 2026-12-15T10:00:00Z", report.CheckedAt)
	}
	if report.OverallStatus != StatusWarning {
		t.Errorf("OverallStatus = %q, want %q", report.OverallStatus, StatusWarning)
	}

	wantOrder := AllowedCheckIDs()
	if len(report.Items) != len(wantOrder) {
		t.Fatalf("len(Items) = %d, want %d", len(report.Items), len(wantOrder))
	}
	for i, id := range wantOrder {
		if report.Items[i].ID != id {
			t.Errorf("Items[%d].ID = %q, want %q", i, report.Items[i].ID, id)
		}
		if report.Items[i].Details == nil {
			t.Errorf("Items[%d].Details must not be nil", i)
		}
	}
	if report.Items[1].Status != StatusWarning {
		t.Errorf("timed out SSL item status = %q, want warning", report.Items[1].Status)
	}
	if report.Items[0].Status != StatusHealthy || report.Items[2].Status != StatusHealthy || report.Items[3].Status != StatusHealthy {
		t.Errorf("healthy sibling checks should not fail when one probe times out: %+v", report.Items)
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatalf("json.Marshal(report): %v", err)
	}
	if strings.Contains(string(raw), `"details":null`) {
		t.Errorf("serialized Report must encode empty Details as [] rather than null: %s", string(raw))
	}
}

func TestEngineRejectsIllegalCheckID(t *testing.T) {
	t.Parallel()

	engine := NewEngine(Deps{})
	for _, bad := range []CheckID{"", "../hosts", "unknown_check"} {
		if _, err := engine.RunOne(context.Background(), bad); err == nil {
			t.Errorf("RunOne(%q) should fail", bad)
		}
		if _, err := engine.SelfHeal(context.Background(), bad); err == nil {
			t.Errorf("SelfHeal(%q) should fail", bad)
		}
	}
}

func TestEngineSelfHealRecheckAndUACCancel(t *testing.T) {
	t.Parallel()

	t.Run("healed true when recheck turns healthy", func(t *testing.T) {
		t.Parallel()
		fixed := false
		engine := NewEngine(Deps{
			Probes: map[CheckID]ProbeFunc{
				CheckIDHostsHelper: func(ctx context.Context) (CheckItem, error) {
					if !fixed {
						return CheckItem{ID: CheckIDHostsHelper, Status: StatusWarning, CanSelfHeal: true}, nil
					}
					return CheckItem{ID: CheckIDHostsHelper, Status: StatusHealthy, Summary: "Sinkron"}, nil
				},
			},
			Healers: map[CheckID]HealFunc{
				CheckIDHostsHelper: func(ctx context.Context) (string, error) {
					fixed = true
					return "File hosts disinkronkan", nil
				},
			},
		})

		res, err := engine.SelfHeal(context.Background(), CheckIDHostsHelper)
		if err != nil {
			t.Fatalf("SelfHeal failed: %v", err)
		}
		if !res.Healed || res.Recheck.Status != StatusHealthy {
			t.Fatalf("SelfHeal result = %+v, want Healed=true and Recheck=healthy", res)
		}
	})

	t.Run("UAC cancelled via ERROR_CANCELLED returns friendly HealResult without error", func(t *testing.T) {
		t.Parallel()
		engine := NewEngine(Deps{
			Probes: map[CheckID]ProbeFunc{
				CheckIDNTFSACL: func(ctx context.Context) (CheckItem, error) {
					return CheckItem{ID: CheckIDNTFSACL, Status: StatusCritical, CanSelfHeal: true}, nil
				},
			},
			Healers: map[CheckID]HealFunc{
				CheckIDNTFSACL: func(ctx context.Context) (string, error) {
					return "", syscall.Errno(1223)
				},
			},
		})

		res, err := engine.SelfHeal(context.Background(), CheckIDNTFSACL)
		if err != nil {
			t.Fatalf("SelfHeal UAC cancel should not return RPC error, got: %v", err)
		}
		if res.Healed {
			t.Errorf("Healed = true, want false on UAC cancel")
		}
		if !strings.Contains(strings.ToLower(res.Message), "uac") {
			t.Errorf("Message %q should mention UAC cancellation", res.Message)
		}
		if res.Recheck.ID != CheckIDNTFSACL || res.Recheck.Status != StatusCritical {
			t.Errorf("Recheck not executed properly: %+v", res.Recheck)
		}
	})

	t.Run("healer failure returns error and still executes recheck", func(t *testing.T) {
		t.Parallel()
		rechecked := false
		engine := NewEngine(Deps{
			Probes: map[CheckID]ProbeFunc{
				CheckIDSSLRootCA: func(ctx context.Context) (CheckItem, error) {
					rechecked = true
					return CheckItem{ID: CheckIDSSLRootCA, Status: StatusCritical}, nil
				},
			},
			Healers: map[CheckID]HealFunc{
				CheckIDSSLRootCA: func(ctx context.Context) (string, error) {
					return "", errors.New("certutil exit 1")
				},
			},
		})

		res, err := engine.SelfHeal(context.Background(), CheckIDSSLRootCA)
		if err == nil {
			t.Fatalf("expected error on healer failure")
		}
		if res.Healed || !rechecked {
			t.Fatalf("res=%+v rechecked=%v, want Healed=false and rechecked=true", res, rechecked)
		}
	})
}
