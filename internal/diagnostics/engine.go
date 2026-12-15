package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"time"
)

const (
	// DefaultCheckTimeout limits each individual diagnostic probe so one hanging check cannot stall the report.
	DefaultCheckTimeout = 5 * time.Second

	uacCancelledErrno syscall.Errno = 1223
)

// ErrUACCancelled indicates that the Windows UAC elevation prompt was declined or cancelled by the user.
var ErrUACCancelled = errors.New("elevasi UAC dibatalkan oleh pengguna")

// ProbeFunc executes a single read-only diagnostic check.
type ProbeFunc func(ctx context.Context) (CheckItem, error)

// HealFunc executes a targeted self-heal action and returns a human-readable summary on success.
type HealFunc func(ctx context.Context) (string, error)

// ProjectInfo captures the active project metadata needed by diagnostic checks.
type ProjectInfo struct {
	Domain     string
	SSLEnabled bool
}

// Deps injects read-only probes, controlled healers, and runtime state into Engine for deterministic testing.
type Deps struct {
	Probes         map[CheckID]ProbeFunc
	Healers        map[CheckID]HealFunc
	ActiveProjects func() []ProjectInfo
	OwnedPIDs      func() map[int]bool
	Clock          func() time.Time
	CheckTimeout   time.Duration
}

// Engine orchestrates read-only diagnostic checks and targeted self-heal actions.
type Engine struct {
	probes         map[CheckID]ProbeFunc
	healers        map[CheckID]HealFunc
	activeProjects func() []ProjectInfo
	ownedPIDs      func() map[int]bool
	clock          func() time.Time
	checkTimeout   time.Duration
}

// NewEngine constructs an Engine with defensive copies of probe and healer registries.
func NewEngine(deps Deps) *Engine {
	probes := make(map[CheckID]ProbeFunc, len(deps.Probes))
	for id, fn := range deps.Probes {
		if fn != nil {
			probes[id] = fn
		}
	}
	healers := make(map[CheckID]HealFunc, len(deps.Healers))
	for id, fn := range deps.Healers {
		if fn != nil {
			healers[id] = fn
		}
	}

	clock := deps.Clock
	if clock == nil {
		clock = time.Now
	}
	timeout := deps.CheckTimeout
	if timeout <= 0 {
		timeout = DefaultCheckTimeout
	}

	return &Engine{
		probes:         probes,
		healers:        healers,
		activeProjects: deps.ActiveProjects,
		ownedPIDs:      deps.OwnedPIDs,
		clock:          clock,
		checkTimeout:   timeout,
	}
}

// RunAll executes all allowed diagnostic checks in parallel and preserves AllowedCheckIDs order.
func (e *Engine) RunAll(ctx context.Context) Report {
	if ctx == nil {
		ctx = context.Background()
	}

	ids := AllowedCheckIDs()
	items := make([]CheckItem, len(ids))

	var wg sync.WaitGroup
	wg.Add(len(ids))
	for i, id := range ids {
		go func(slot int, checkID CheckID) {
			defer wg.Done()
			items[slot] = e.runCheckWithTimeout(ctx, checkID)
		}(i, id)
	}
	wg.Wait()

	return Report{
		CheckedAt:     e.clock().UTC().Format(time.RFC3339),
		OverallStatus: ComputeOverallStatus(items),
		Items:         items,
	}
}

// RunOne executes a single read-only diagnostic check for a validated CheckID.
func (e *Engine) RunOne(ctx context.Context, id CheckID) (CheckItem, error) {
	if !IsValidCheckID(id) {
		return CheckItem{}, fmt.Errorf("diagnostics: check ID %q tidak valid", id)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return e.runCheckWithTimeout(ctx, id), nil
}

// SelfHeal runs the targeted repair action for id, handles UAC cancellation gracefully,
// and always performs a mandatory post-heal recheck.
func (e *Engine) SelfHeal(ctx context.Context, id CheckID) (HealResult, error) {
	if !IsValidCheckID(id) {
		return HealResult{}, fmt.Errorf("diagnostics: check ID %q tidak valid", id)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	healer := e.healers[id]
	if healer == nil {
		recheck, _ := e.RunOne(ctx, id)
		return HealResult{
			CheckID: id,
			Healed:  false,
			Message: "Perbaikan otomatis tidak tersedia untuk pemeriksaan ini",
			Recheck: recheck,
		}, nil
	}

	msg, healErr := healer(ctx)
	recheck, _ := e.RunOne(ctx, id)

	if IsUACCancelled(healErr) {
		return HealResult{
			CheckID: id,
			Healed:  false,
			Message: "Elevasi Administrator (UAC) dibatalkan oleh pengguna. Tidak ada perubahan diterapkan.",
			Recheck: recheck,
		}, nil
	}

	if healErr != nil {
		return HealResult{
			CheckID: id,
			Healed:  false,
			Message: fmt.Sprintf("Perbaikan gagal: %v", healErr),
			Recheck: recheck,
		}, fmt.Errorf("diagnostics: self-heal %s gagal: %w", id, healErr)
	}

	healed := recheck.Status == StatusHealthy
	if msg == "" {
		if healed {
			msg = "Perbaikan selesai dan status kembali sehat"
		} else {
			msg = "Perbaikan selesai namun pemeriksaan ulang masih menemukan kendala"
		}
	}

	return HealResult{
		CheckID: id,
		Healed:  healed,
		Message: msg,
		Recheck: recheck,
	}, nil
}

// IsUACCancelled reports whether err represents Windows UAC cancellation (Win32 ERROR_CANCELLED / 1223).
func IsUACCancelled(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUACCancelled) {
		return true
	}
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == uacCancelledErrno
}

type probeOutcome struct {
	item CheckItem
	err  error
}

func (e *Engine) runCheckWithTimeout(ctx context.Context, id CheckID) CheckItem {
	probe := e.probes[id]
	if probe == nil {
		return normalizeCheckItem(id, CheckItem{
			ID:            id,
			Title:         defaultCheckTitle(id),
			Status:        StatusWarning,
			Summary:       "Probe diagnostik belum dikonfigurasi",
			Details:       []string{fmt.Sprintf("Probe untuk %s tidak tersedia", id)},
			CanSelfHeal:   false,
			RequiresAdmin: defaultRequiresAdmin(id),
		})
	}

	checkCtx, cancel := context.WithTimeout(ctx, e.checkTimeout)
	defer cancel()

	ch := make(chan probeOutcome, 1)
	go func() {
		item, err := probe(checkCtx)
		ch <- probeOutcome{item: item, err: err}
	}()

	select {
	case out := <-ch:
		if out.err != nil {
			return normalizeCheckItem(id, CheckItem{
				ID:            id,
				Title:         defaultCheckTitle(id),
				Status:        StatusWarning,
				Summary:       "Pemeriksaan gagal dijalankan",
				Details:       []string{out.err.Error()},
				CanSelfHeal:   false,
				RequiresAdmin: defaultRequiresAdmin(id),
			})
		}
		return normalizeCheckItem(id, out.item)

	case <-checkCtx.Done():
		return normalizeCheckItem(id, CheckItem{
			ID:            id,
			Title:         defaultCheckTitle(id),
			Status:        StatusWarning,
			Summary:       "Pemeriksaan melebihi batas waktu",
			Details:       []string{fmt.Sprintf("Timeout (%s): %v", e.checkTimeout, checkCtx.Err())},
			CanSelfHeal:   false,
			RequiresAdmin: defaultRequiresAdmin(id),
		})
	}
}

func normalizeCheckItem(id CheckID, item CheckItem) CheckItem {
	item.ID = id
	if item.Title == "" {
		item.Title = defaultCheckTitle(id)
	}
	if item.Details == nil {
		item.Details = []string{}
	}
	return item
}

func defaultCheckTitle(id CheckID) string {
	switch id {
	case CheckIDNTFSACL:
		return "Keamanan NTFS ACL"
	case CheckIDSSLRootCA:
		return "SSL & Root CA"
	case CheckIDPortConflicts:
		return "Konflik Port & Hyper-V/WSL"
	case CheckIDHostsHelper:
		return "Helper & File Hosts"
	default:
		return string(id)
	}
}

func defaultRequiresAdmin(id CheckID) bool {
	switch id {
	case CheckIDNTFSACL, CheckIDSSLRootCA, CheckIDHostsHelper:
		return true
	default:
		return false
	}
}
