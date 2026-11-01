// Package flags holds the switch model and the bucketing formula that decides
// which users see the new code. The SDK must use the exact same formula.
package flags

import (
	"hash/fnv"
	"regexp"
	"time"
)

type Flag struct {
	Key           string     `json:"key"`
	Environment   string     `json:"environment"`
	Description   string     `json:"description"`
	Enabled       bool       `json:"enabled"`
	Percentage    int        `json:"percentage"`
	Version       int64      `json:"version"`
	AutoRollback  bool       `json:"auto_rollback"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	FullRolloutAt *time.Time `json:"full_rollout_at,omitempty"`
	Deleted       bool       `json:"deleted,omitempty"`
}

// Change is what travels over Redis Pub/Sub when a flag is saved.
type Change struct {
	Flag      Flag      `json:"flag"`
	ChangedBy string    `json:"changed_by"`
	At        time.Time `json:"at"`
}

var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

// ValidKey allows lowercase letters, digits and dashes, e.g. "payment-2026-11-01".
func ValidKey(k string) bool { return keyPattern.MatchString(k) }

// Bucket turns (flag, user) into a fixed number 0–99. The flag key is part of
// the input so a user who is in the first 5% of one flag isn't automatically in
// the first 5% of every flag. FNV-1a: fast, no allocations, stable across languages.
func Bucket(flagKey, userID string) int {
	h := fnv.New32a()
	h.Write([]byte(flagKey))
	h.Write([]byte{':'})
	h.Write([]byte(userID))
	return int(h.Sum32() % 100)
}

// IsEnabledFor reports whether this user falls inside the rollout.
// Raising the percentage never removes anyone: bucket < 5 implies bucket < 25.
func (f Flag) IsEnabledFor(userID string) bool {
	if !f.Enabled || f.Deleted {
		return false
	}
	return Bucket(f.Key, userID) < f.Percentage
}
