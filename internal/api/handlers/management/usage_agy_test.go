package management

import (
	"context"
	"errors"
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const agyGood = `{"command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.75,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}`

func newTestAgyReader(out *[]string, runs *int) (*agyUsageReader, *time.Time) {
	clock := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	r := &agyUsageReader{now: func() time.Time { return clock }}
	r.run = func(context.Context) ([]byte, error) {
		*runs++
		if len(*out) == 0 {
			return nil, errAgyUsageUnavailable
		}
		v := (*out)[0]
		*out = (*out)[1:]
		if v == "ERR" {
			return nil, errors.New("agy usage: timeout")
		}
		return []byte(v), nil
	}
	return r, &clock
}

func TestAgyUsageCachesWithinCadence(t *testing.T) {
	out, runs := []string{agyGood}, 0
	r, clock := newTestAgyReader(&out, &runs)
	for i := 0; i < 3; i++ {
		res, _, err := r.read(context.Background())
		if err != nil || len(res.windows) != 1 || res.windows[0].UsedPercent != 25 {
			t.Fatalf("read %d: %+v %v", i, res, err)
		}
		*clock = clock.Add(time.Minute)
	}
	if runs != 1 {
		t.Fatalf("CLI ran %d times within one cadence, want 1", runs)
	}
}

func TestAgyUsageFailureServesStaleThenUnavailable(t *testing.T) {
	out, runs := []string{agyGood, "ERR", `{"status":"ERROR","error":"Please sign in"}`}, 0
	r, clock := newTestAgyReader(&out, &runs)
	if _, _, err := r.read(context.Background()); err != nil {
		t.Fatal(err)
	}
	*clock = clock.Add(agyUsageFloor)
	res, readAt, err := r.read(context.Background())
	if err == nil || len(res.windows) != 1 || readAt.IsZero() {
		t.Fatalf("want stale windows with error, got %+v %v %v", res, readAt, err)
	}
	// A failed run is not retried before the cadence passes.
	*clock = clock.Add(time.Minute)
	r.read(context.Background())
	if runs != 2 {
		t.Fatalf("runs = %d, want 2", runs)
	}
	// Signed-out output after the cache has aged out: unavailable, no windows.
	*clock = clock.Add(agyUsageMaxAge)
	res, readAt, err = r.read(context.Background())
	if err == nil || len(res.windows) != 0 || !readAt.IsZero() {
		t.Fatalf("want unavailable, got %+v %v %v", res, readAt, err)
	}
}

func TestPollAntigravityUsageNeverNeedsTokenOrNetwork(t *testing.T) {
	out, runs := []string{"ERR"}, 0
	r, _ := newTestAgyReader(&out, &runs)
	old := agyUsage
	agyUsage = r
	t.Cleanup(func() { agyUsage = old })
	auth := &coreauth.Auth{ID: "a", Provider: "antigravity"}
	rec := pollAntigravityUsage(context.Background(), auth, usageRecord{}, time.Now())
	if rec.Error == "" || len(rec.Windows) != 0 || rec.Source != agyUsageSource || rec.PollFailures != 1 {
		t.Fatalf("unexpected record %+v", rec)
	}
}
