// Package audit describes one entry in the change history.
package audit

import (
	"encoding/json"
	"time"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
)

// Who made automatic changes.
const (
	ByCanary   = "canary-engine"
	ByRollback = "auto-rollback"
)

type Entry struct {
	ID          int64           `json:"id"`
	FlagKey     string          `json:"flag_key"`
	Environment string          `json:"environment"`
	OldValue    json.RawMessage `json:"old_value"`
	NewValue    json.RawMessage `json:"new_value"`
	ChangedBy   string          `json:"changed_by"`
	Reason      string          `json:"reason"`
	ChangedAt   time.Time       `json:"changed_at"`
}

// Snapshot is the part of a flag worth keeping in history (no timestamps or versions noise).
func Snapshot(f *flags.Flag) []byte {
	if f == nil {
		return nil
	}
	b, _ := json.Marshal(struct {
		Enabled      bool   `json:"enabled"`
		Percentage   int    `json:"percentage"`
		Description  string `json:"description"`
		AutoRollback bool   `json:"auto_rollback"`
		Deleted      bool   `json:"deleted,omitempty"`
	}{f.Enabled, f.Percentage, f.Description, f.AutoRollback, f.Deleted})
	return b
}
