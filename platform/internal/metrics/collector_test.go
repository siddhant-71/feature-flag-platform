package metrics

import (
	"math"
	"testing"
)

func TestQuantileFromHistogram(t *testing.T) {
	s := NewStats()
	// 100 requests evenly in (100, 150] ms → p50 ≈ 125, p99 ≈ 149.5.
	s.Latency[BucketIndex(120)] = 100
	if q := s.Quantile(0.5); math.Abs(q-125) > 0.01 {
		t.Errorf("p50 = %v, want 125", q)
	}
	if q := s.Quantile(0.99); math.Abs(q-149.5) > 0.01 {
		t.Errorf("p99 = %v, want 149.5", q)
	}
}

func TestBucketIndexEdges(t *testing.T) {
	if BucketIndex(0) != 0 || BucketIndex(5) != 0 || BucketIndex(5.1) != 1 {
		t.Error("low edges wrong")
	}
	if BucketIndex(1e9) != len(Bounds) {
		t.Error("very slow requests should land in the +Inf bucket")
	}
}

func TestEventValidate(t *testing.T) {
	good := []Event{
		{Flag: "upi-autopay", Group: GroupNew, LatencyMs: 12},
		{Flag: "upi-autopay", Group: GroupOld, Type: "business", Name: "payment", Failed: true},
	}
	for _, e := range good {
		if err := e.Validate(); err != nil {
			t.Errorf("%+v: %v", e, err)
		}
	}
	bad := []Event{
		{Flag: "upi-autopay", Group: "canary"},
		{Flag: "Bad Key", Group: GroupNew},
		{Flag: "upi-autopay", Group: GroupNew, Type: "business"},
		{Flag: "upi-autopay", Group: GroupNew, LatencyMs: -1},
	}
	for _, e := range bad {
		if e.Validate() == nil {
			t.Errorf("%+v should be rejected", e)
		}
	}
}
