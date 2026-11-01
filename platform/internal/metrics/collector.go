// Package metrics is the Metrics Collector. Apps report each request's outcome
// tagged with the flag and group ("new" = got the new code, "old" = didn't).
//
// Counts go to Redis in 10-second buckets so the canary engine can sum any
// time window, and to Prometheus so Grafana can chart new vs old.
package metrics

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/redis/go-redis/v9"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
)

const (
	GroupNew = "new"
	GroupOld = "old"

	bucketSeconds = 10
	keepFor       = 48 * time.Hour
	MaxBatch      = 5000
)

// Bounds are the latency histogram edges in ms. The last bucket is "slower than 10 s".
var Bounds = []float64{5, 10, 25, 50, 75, 100, 150, 200, 300, 400, 500, 750, 1000, 1500, 2000, 3000, 5000, 10000}

// NumBuckets includes the final +Inf bucket.
var NumBuckets = len(Bounds) + 1

func BucketIndex(ms float64) int {
	for i, b := range Bounds {
		if ms <= b {
			return i
		}
	}
	return len(Bounds)
}

type Event struct {
	Flag  string `json:"flag"`
	Group string `json:"group"`          // "new" or "old"
	Type  string `json:"type,omitempty"` // "request" (default) or "business"

	// request events
	Error     bool    `json:"error,omitempty"`
	LatencyMs float64 `json:"latency_ms,omitempty"`

	// business events, e.g. {name: "payment", failed: true}
	Name   string `json:"name,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

var namePattern = regexp.MustCompile(`^[a-z0-9_-]{1,50}$`)

func (e Event) Validate() error {
	if !flags.ValidKey(e.Flag) {
		return fmt.Errorf("bad flag %q", e.Flag)
	}
	if e.Group != GroupNew && e.Group != GroupOld {
		return fmt.Errorf("group must be %q or %q", GroupNew, GroupOld)
	}
	switch e.Type {
	case "", "request":
		if e.LatencyMs < 0 {
			return errors.New("latency_ms must be >= 0")
		}
	case "business":
		if !namePattern.MatchString(e.Name) {
			return fmt.Errorf("bad business metric name %q", e.Name)
		}
	default:
		return fmt.Errorf("unknown type %q", e.Type)
	}
	return nil
}

var (
	promRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ff_app_requests_total", Help: "Requests reported by apps, per flag and group.",
	}, []string{"env", "flag", "group"})
	promErrors = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ff_app_errors_total", Help: "Failed requests reported by apps, per flag and group.",
	}, []string{"env", "flag", "group"})
	promLatency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "ff_app_latency_ms", Help: "Request latency reported by apps.", Buckets: Bounds,
	}, []string{"env", "flag", "group"})
	promBusiness = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ff_app_business_total", Help: "Business outcomes reported by apps.",
	}, []string{"env", "flag", "group", "name", "outcome"})
)

type Collector struct {
	rdb *redis.Client
}

func NewCollector(rdb *redis.Client) *Collector { return &Collector{rdb: rdb} }

func bucketKey(env, flag, group string, bucket int64) string {
	return "ff:m:" + env + ":" + flag + ":" + group + ":" + strconv.FormatInt(bucket, 10)
}

// Record adds a batch of already-validated events. They are summed in memory
// first so a batch of 1,000 events becomes a handful of Redis commands.
func (c *Collector) Record(ctx context.Context, env string, events []Event, now time.Time) error {
	bucket := now.Unix() / bucketSeconds
	sums := map[string]map[string]int64{}
	add := func(key, field string, n int64) {
		m, ok := sums[key]
		if !ok {
			m = map[string]int64{}
			sums[key] = m
		}
		m[field] += n
	}

	for _, e := range events {
		key := bucketKey(env, e.Flag, e.Group, bucket)
		if e.Type == "business" {
			add(key, "b:"+e.Name+":n", 1)
			outcome := "ok"
			if e.Failed {
				add(key, "b:"+e.Name+":f", 1)
				outcome = "failed"
			}
			promBusiness.WithLabelValues(env, e.Flag, e.Group, e.Name, outcome).Inc()
			continue
		}
		add(key, "req", 1)
		add(key, "l"+strconv.Itoa(BucketIndex(e.LatencyMs)), 1)
		promRequests.WithLabelValues(env, e.Flag, e.Group).Inc()
		promLatency.WithLabelValues(env, e.Flag, e.Group).Observe(e.LatencyMs)
		if e.Error {
			add(key, "err", 1)
			promErrors.WithLabelValues(env, e.Flag, e.Group).Inc()
		}
	}

	pipe := c.rdb.Pipeline()
	for key, fields := range sums {
		for f, n := range fields {
			pipe.HIncrBy(ctx, key, f, n)
		}
		pipe.Expire(ctx, key, keepFor)
	}
	_, err := pipe.Exec(ctx)
	return err
}

type Rate struct {
	N    int64 `json:"n"`
	Fail int64 `json:"fail"`
}

func (r Rate) Value() float64 {
	if r.N == 0 {
		return 0
	}
	return float64(r.Fail) / float64(r.N)
}

// Stats is the sum of every bucket in a time window for one flag + group.
type Stats struct {
	Requests int64           `json:"requests"`
	Errors   int64           `json:"errors"`
	Latency  []int64         `json:"latency"` // count per Bounds bucket (+Inf last)
	Business map[string]Rate `json:"business"`
}

func NewStats() Stats {
	return Stats{Latency: make([]int64, NumBuckets), Business: map[string]Rate{}}
}

func (s Stats) ErrorRate() Rate { return Rate{N: s.Requests, Fail: s.Errors} }

// Quantile estimates the q-th latency (e.g. 0.99) in ms by interpolating
// inside the histogram bucket that holds it.
func (s Stats) Quantile(q float64) float64 {
	var total int64
	for _, n := range s.Latency {
		total += n
	}
	if total == 0 {
		return 0
	}
	rank := q * float64(total)
	var seen float64
	for i, n := range s.Latency {
		if n == 0 {
			continue
		}
		if seen+float64(n) >= rank {
			if i == len(Bounds) {
				return Bounds[len(Bounds)-1] // slower than the last edge; report the edge
			}
			lo := 0.0
			if i > 0 {
				lo = Bounds[i-1]
			}
			return lo + (Bounds[i]-lo)*(rank-seen)/float64(n)
		}
		seen += float64(n)
	}
	return Bounds[len(Bounds)-1]
}

// QuantileBucket is the histogram bucket that holds the q-th latency.
func (s Stats) QuantileBucket(q float64) int {
	return BucketIndex(s.Quantile(q))
}

// CountAbove is how many requests landed in buckets after idx.
func (s Stats) CountAbove(idx int) int64 {
	var n int64
	for i := idx + 1; i < len(s.Latency); i++ {
		n += s.Latency[i]
	}
	return n
}

// Window sums buckets that start at or after from and at or before to.
// Starting on a whole bucket keeps data from the previous step out.
func (c *Collector) Window(ctx context.Context, env, flag, group string, from, to time.Time) (Stats, error) {
	first := (from.Unix() + bucketSeconds - 1) / bucketSeconds
	last := to.Unix() / bucketSeconds
	s := NewStats()
	if last < first {
		return s, nil
	}
	pipe := c.rdb.Pipeline()
	cmds := make([]*redis.MapStringStringCmd, 0, last-first+1)
	for b := first; b <= last; b++ {
		cmds = append(cmds, pipe.HGetAll(ctx, bucketKey(env, flag, group, b)))
	}
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return s, err
	}
	for _, cmd := range cmds {
		for field, val := range cmd.Val() {
			n, _ := strconv.ParseInt(val, 10, 64)
			switch {
			case field == "req":
				s.Requests += n
			case field == "err":
				s.Errors += n
			case strings.HasPrefix(field, "l"):
				if i, err := strconv.Atoi(field[1:]); err == nil && i >= 0 && i < NumBuckets {
					s.Latency[i] += n
				}
			case strings.HasPrefix(field, "b:"):
				// b:<name>:n or b:<name>:f
				name, kind := field[2:len(field)-2], field[len(field)-1]
				r := s.Business[name]
				if kind == 'n' {
					r.N += n
				} else {
					r.Fail += n
				}
				s.Business[name] = r
			}
		}
	}
	return s, nil
}
