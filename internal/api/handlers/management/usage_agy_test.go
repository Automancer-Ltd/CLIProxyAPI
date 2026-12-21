package management

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	gjson "github.com/MoeForge/moego/ojson"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

const agyGood = `{"command":{"name":"usage","data":{"groups":[{"name":"Gemini","buckets":[{"window":"5h","remaining_fraction":0.75,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}`

func newTestAgyReader(out *[]string, runs *int) (*agyUsageReader, *time.Time) {
	clock := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	r := &agyUsageReader{now: func() time.Time { return clock }, account: func(context.Context) (string, error) { return "gmail@example.test", nil }}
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
	auth := &coreauth.Auth{ID: "a", Provider: "antigravity", Metadata: map[string]any{"email": "gmail@example.test"}}
	rec := pollAntigravityUsage(context.Background(), auth, usageRecord{}, time.Now(), nil)
	if rec.Error == "" || len(rec.Windows) != 0 || rec.Source != agyUsageSource || rec.PollFailures != 1 {
		t.Fatalf("unexpected record %+v", rec)
	}
}

func TestAgyUsageNeverCopiedToAnotherAccount(t *testing.T) {
	out, runs := []string{agyGood}, 0
	r, _ := newTestAgyReader(&out, &runs)
	gmail := &coreauth.Auth{ID: "g", Provider: "antigravity", Metadata: map[string]any{"email": "Gmail@Example.test"}}
	wilyas := &coreauth.Auth{ID: "w", Provider: "antigravity", Metadata: map[string]any{"email": "w@example.test"}}
	noEmail := &coreauth.Auth{ID: "n", Provider: "antigravity"}
	if res, _, err := r.readFor(context.Background(), gmail); err != nil || len(res.windows) != 1 {
		t.Fatalf("matching account: %+v %v", res, err)
	}
	for _, a := range []*coreauth.Auth{wilyas, noEmail} {
		if res, at, err := r.readFor(context.Background(), a); err == nil || len(res.windows) != 0 || !at.IsZero() {
			t.Fatalf("%s got another account's reading: %+v %v", a.ID, res, err)
		}
	}
	if runs != 1 {
		t.Fatalf("runs = %d", runs)
	}
}

func TestAgyUsageUnknownAccountIsUnavailable(t *testing.T) {
	out, runs := []string{agyGood}, 0
	r, _ := newTestAgyReader(&out, &runs)
	r.account = func(context.Context) (string, error) { return "", errAgyUsageUnavailable }
	a := &coreauth.Auth{ID: "g", Metadata: map[string]any{"email": "gmail@example.test"}}
	if res, _, err := r.readFor(context.Background(), a); err == nil || len(res.windows) != 0 {
		t.Fatalf("want unavailable, got %+v %v", res, err)
	}
}

func TestAgyUsageReadsTwoOfficialSessionsIndependently(t *testing.T) {
	localOutput, localRuns := []string{agyGood}, 0
	remoteOutput, remoteRuns := []string{strings.Replace(agyGood, "0.75", "0.25", 1)}, 0
	local, _ := newTestAgyReader(&localOutput, &localRuns)
	remote, _ := newTestAgyReader(&remoteOutput, &remoteRuns)
	remote.account = func(context.Context) (string, error) { return "w@example.test", nil }
	old := agyUsage
	agyUsage = local
	agyRemote.Store("second-cli", remote)
	t.Cleanup(func() {
		agyUsage = old
		agyRemote.Delete("second-cli")
	})
	hosts := map[string]string{"w@example.test": "second-cli", "wrong@example.test": "second-cli"}
	for email, used := range map[string]float64{"gmail@example.test": 25, "w@example.test": 75} {
		auth := &coreauth.Auth{Provider: "antigravity", Metadata: map[string]any{"email": email}}
		got, _, err := readAgyUsageFor(context.Background(), auth, hosts)
		if err != nil || len(got.windows) != 1 || got.windows[0].UsedPercent != used {
			t.Fatalf("%s: got %+v, %v", email, got.windows, err)
		}
	}
	wrong := &coreauth.Auth{Provider: "antigravity", Metadata: map[string]any{"email": "wrong@example.test"}}
	if got, at, err := readAgyUsageFor(context.Background(), wrong, hosts); err == nil || !at.IsZero() || len(got.windows) != 0 {
		t.Fatalf("mismatched remote account returned quota: %+v, %v", got.windows, err)
	}
	if localRuns != 1 || remoteRuns != 1 {
		t.Fatalf("quota reads: local %d, remote %d", localRuns, remoteRuns)
	}
}

func TestAgyUsageDiscardsAccountSwitchDuringRead(t *testing.T) {
	out, runs := []string{agyGood}, 0
	r, _ := newTestAgyReader(&out, &runs)
	accounts := []string{"gmail@example.test", "w@example.test"}
	r.account = func(context.Context) (string, error) {
		email := accounts[0]
		accounts = accounts[1:]
		return email, nil
	}
	auth := &coreauth.Auth{Provider: "antigravity", Metadata: map[string]any{"email": "gmail@example.test"}}
	if got, at, err := r.readFor(context.Background(), auth); err == nil || !at.IsZero() || len(got.windows) != 0 {
		t.Fatalf("account switched during quota read: %+v, %v", got.windows, err)
	}
}

func TestAgyUsageIgnoresUnattributedSavedQuota(t *testing.T) {
	auth := &coreauth.Auth{ID: "w", Provider: "antigravity", Metadata: map[string]any{"email": "w@example.test"}}
	store := usageStore{}
	for _, email := range []string{"", "gmail@example.test", "w@example.test"} {
		store.set(auth.ID, usageRecord{UsageAccount: email, FetchedAt: time.Unix(1, 0)})
		if kept := !store.getFor(auth).FetchedAt.IsZero(); kept != (email == "w@example.test") {
			t.Fatalf("saved quota for %q: kept=%t", email, kept)
		}
	}
}

// The retired third-party pool (Claude and GPT through Antigravity) is never reported;
// the Gemini windows are (t42450). Shape captured from agy on m6, 21 Dec 2026.
func TestAntigravityUsageSkipsThirdPartyPool(t *testing.T) {
	body := gjson.Parse(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.69,"reset_time":"2026-12-27T20:33:43Z"},
			{"id":"gemini-5h","window":"5h","remaining_fraction":0.98,"reset_time":"2026-12-21T21:40:27Z"}]},
		{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":1},{"id":"3p-5h","window":"5h","remaining_fraction":1}]},
		{"name":"Pool","buckets":[{"id":"3p-5h","window":"5h","remaining_fraction":0.5}]}]}}}`)
	res := parseAntigravityUsage(body)
	if len(res.windows) != 2 {
		t.Fatalf("windows = %+v, want the two Gemini windows only", res.windows)
	}
	for _, w := range res.windows {
		if w.Label != "Gemini Models" {
			t.Fatalf("window %+v is not the Gemini pool", w)
		}
	}
}

// A Google Workspace seat succeeds with empty buckets and sends the user to the
// administrator; that is reported plainly, with no invented figure (t42450).
func TestAgyUsageWorkspaceSeatSaysSo(t *testing.T) {
	seat := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","description":"Your Gemini usage draws from your quota, with optional pay-as-you-go overages managed by your administrator. Contact your administrator for usage details.","buckets":[]},
		{"name":"Third-Party Models","description":"Not included in base quota. Usage is billed pay-as-you-go. Contact your administrator for access.","buckets":[]}]}}}`
	out, runs := []string{seat}, 0
	r, _ := newTestAgyReader(&out, &runs)
	res, readAt, err := r.read(context.Background())
	if !errors.Is(err, errAgyWorkspaceSeat) || !readAt.IsZero() || len(res.windows) != 0 {
		t.Fatalf("got %+v %v %v, want the Workspace seat message and no reading", res, readAt, err)
	}
	if err.Error() != "Google reports no per-user usage for this Workspace seat" {
		t.Fatalf("message = %q", err.Error())
	}
	empty := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[]}]}}}`
	if agyWorkspaceSeat(gjson.Parse(empty)) {
		t.Fatal("empty buckets without the administrator wording are not a Workspace seat")
	}
}
