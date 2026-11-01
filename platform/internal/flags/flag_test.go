package flags

import (
	"strconv"
	"testing"
)

func TestBucketIsStable(t *testing.T) {
	a := Bucket("upi-autopay", "rahul123")
	for i := 0; i < 100; i++ {
		if Bucket("upi-autopay", "rahul123") != a {
			t.Fatal("same input gave a different bucket")
		}
	}
}

func TestBucketIsEvenlySpread(t *testing.T) {
	const users = 100_000
	counts := make([]int, 100)
	for i := 0; i < users; i++ {
		counts[Bucket("upi-autopay", "user-"+strconv.Itoa(i))]++
	}
	// Each bucket should get ~1,000 users; allow ±15%.
	for b, n := range counts {
		if n < 850 || n > 1150 {
			t.Errorf("bucket %d got %d users, want ~1000", b, n)
		}
	}
}

func TestRaisingPercentageNeverKicksAnyoneOut(t *testing.T) {
	f := Flag{Key: "upi-autopay", Enabled: true}
	for i := 0; i < 10_000; i++ {
		uid := "user-" + strconv.Itoa(i)
		f.Percentage = 5
		in5 := f.IsEnabledFor(uid)
		f.Percentage = 25
		if in5 && !f.IsEnabledFor(uid) {
			t.Fatalf("%s was in at 5%% but out at 25%%", uid)
		}
	}
}

func TestDisabledOrDeletedIsAlwaysOff(t *testing.T) {
	if (Flag{Key: "x", Enabled: false, Percentage: 100}).IsEnabledFor("u") {
		t.Error("disabled flag returned true")
	}
	if (Flag{Key: "x", Enabled: true, Percentage: 100, Deleted: true}).IsEnabledFor("u") {
		t.Error("deleted flag returned true")
	}
}

func TestValidKey(t *testing.T) {
	for _, k := range []string{"upi-autopay", "payment-2026-11-01", "a"} {
		if !ValidKey(k) {
			t.Errorf("%q should be valid", k)
		}
	}
	for _, k := range []string{"", "Upper", "has space", "-leading", "under_score"} {
		if ValidKey(k) {
			t.Errorf("%q should be invalid", k)
		}
	}
}

func BenchmarkIsEnabledFor(b *testing.B) {
	f := Flag{Key: "upi-autopay", Enabled: true, Percentage: 25}
	b.ReportAllocs()
	for b.Loop() {
		f.IsEnabledFor("rahul123")
	}
}
