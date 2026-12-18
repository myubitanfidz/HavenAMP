// Package diagnostics defines contracts and pure helpers for HavenAMP system health checks and self-heal actions.
package diagnostics

// CheckID uniquely identifies a supported diagnostic check within a fixed allowlist.
type CheckID string

const (
	CheckIDNTFSACL       CheckID = "ntfs_acl"
	CheckIDSSLRootCA     CheckID = "ssl_root_ca"
	CheckIDPortConflicts CheckID = "port_conflicts"
	CheckIDHostsHelper   CheckID = "hosts_helper"
)

// Status represents the health severity of an individual check or the aggregated report.
type Status string

const (
	StatusHealthy  Status = "healthy"
	StatusWarning  Status = "warning"
	StatusCritical Status = "critical"
)

// CheckItem holds the diagnostic outcome and optional self-heal metadata for one subsystem.
type CheckItem struct {
	ID              CheckID               `json:"id"`
	Title           string                `json:"title"`
	Status          Status                `json:"status"`
	Summary         string                `json:"summary"`
	Details         []string              `json:"details"`
	Conflicts       []PortConflictProcess `json:"conflicts,omitempty"`
	CanSelfHeal     bool                  `json:"canSelfHeal"`
	RequiresAdmin   bool                  `json:"requiresAdmin"`
	SuggestedAction string                `json:"suggestedAction,omitempty"`
	SuggestedPort   int                   `json:"suggestedPort,omitempty"`
}

// Report aggregates all diagnostic checks taken at a single point in time.
type Report struct {
	CheckedAt     string      `json:"checkedAt"`
	OverallStatus Status      `json:"overallStatus"`
	Items         []CheckItem `json:"items"`
}

// HealResult reports the outcome of a targeted self-heal action along with a mandatory recheck.
type HealResult struct {
	CheckID CheckID   `json:"checkId"`
	Healed  bool      `json:"healed"`
	Message string    `json:"message"`
	Recheck CheckItem `json:"recheck"`
}

var allowedCheckOrder = []CheckID{
	CheckIDNTFSACL,
	CheckIDSSLRootCA,
	CheckIDPortConflicts,
	CheckIDHostsHelper,
}

// AllowedCheckIDs returns a defensive copy of all supported diagnostic check IDs in display order.
func AllowedCheckIDs() []CheckID {
	out := make([]CheckID, len(allowedCheckOrder))
	copy(out, allowedCheckOrder)
	return out
}

// IsValidCheckID reports whether id belongs to the fixed diagnostic allowlist.
func IsValidCheckID(id CheckID) bool {
	for _, allowed := range allowedCheckOrder {
		if id == allowed {
			return true
		}
	}
	return false
}

// ComputeOverallStatus returns the highest severity found across items.
// Unrecognized non-empty statuses escalate to StatusWarning so anomalies are never masked as healthy.
func ComputeOverallStatus(items []CheckItem) Status {
	overall := StatusHealthy
	for _, item := range items {
		switch item.Status {
		case StatusCritical:
			return StatusCritical
		case StatusWarning:
			overall = StatusWarning
		case StatusHealthy:
		default:
			overall = StatusWarning
		}
	}
	return overall
}
