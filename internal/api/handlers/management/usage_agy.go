package management

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	gjson "github.com/MoeForge/moego/ojson"
	"github.com/MoeForge/moego/regexp"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Antigravity allowance monitoring reads Google's own signed-in `agy usage --json`
// and nothing else (t39245, owner choice B, 16 Dec 2026). The router never reads
// the credential's token for it and never calls a quota endpoint; when the CLI is
// missing, signed out or slow the reading is reported stale or unavailable.
const (
	agyUsageSource  = "agy usage --json"
	agyUsageFloor   = 15 * time.Minute // conservative cadence: one CLI read at most this often
	agyUsageTimeout = 30 * time.Second
	agyUsageMaxAge  = time.Hour // a cached reading older than this is unavailable, not stale
)

var errAgyUsageUnavailable = errors.New("agy usage unavailable")

// errAgyWorkspaceSeat is a Google Workspace (Gemini Team) seat: agy succeeds but Google
// keeps the figures with the administrator and gives no per-user number
// (google-antigravity/antigravity-cli issue 2628). No percentage is invented for it.
var errAgyWorkspaceSeat = errors.New("Google reports no per-user usage for this Workspace seat")

// agyWorkspaceSeat reports a successful agy reading whose groups all have empty buckets
// and point at the administrator for usage details.
func agyWorkspaceSeat(body gjson.Result) bool {
	if !strings.EqualFold(body.Get("status").String(), "SUCCESS") {
		return false
	}
	admin := false
	for _, group := range body.Get("command.data.groups").Array() {
		if len(group.Get("buckets").Array()) > 0 {
			return false
		}
		if strings.Contains(strings.ToLower(group.Get("description").String()), "contact your administrator for usage details") {
			admin = true
		}
	}
	return admin
}

// agyUsageReader caches one official CLI session's quota and the account that produced it.
type agyUsageReader struct {
	mu        sync.Mutex
	run       func(ctx context.Context) ([]byte, error)
	account   func(ctx context.Context) (string, error) // email of the CLI's signed-in account
	now       func() time.Time
	result    usageResult
	email     string // the account that produced result
	readAt    time.Time
	attemptAt time.Time
	lastErr   error
}

var (
	agyUsage      = newAgyUsageReader("")
	agyRemote     sync.Map
	agySignedInRe = regexp.MustCompile(`Signed in as (\S+@\S+)`)
	agySSHHostRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
)

func newAgyUsageReader(host string) *agyUsageReader {
	return &agyUsageReader{
		now: time.Now,
		run: func(ctx context.Context) ([]byte, error) {
			return runAgyCommand(ctx, host, "usage", "--json")
		},
		account: func(ctx context.Context) (string, error) {
			out, err := runAgyCommand(ctx, host, "login", "--status")
			if err != nil {
				return "", err
			}
			m := agySignedInRe.FindStringSubmatch(string(out))
			if m == nil {
				return "", fmt.Errorf("%w: cannot establish account", errAgyUsageUnavailable)
			}
			return strings.ToLower(m[1]), nil
		},
	}
}

// agyCredentialEmail is the account a credential belongs to, lower-cased; empty if unknown.
func agyCredentialEmail(auth *coreauth.Auth) string {
	if auth == nil {
		return ""
	}
	if v, ok := auth.Metadata["email"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.ToLower(strings.TrimSpace(v))
	}
	return strings.ToLower(strings.TrimSpace(auth.Attributes["email"]))
}

// readFor returns the CLI reading only when the CLI's signed-in account is this credential's
// account. Otherwise there is no reading: one account's quota is never shown for another.
func (r *agyUsageReader) readFor(ctx context.Context, auth *coreauth.Auth) (usageResult, time.Time, error) {
	result, readAt, email, err := r.readAccount(ctx)
	want := agyCredentialEmail(auth)
	if readAt.IsZero() {
		return result, readAt, err
	}
	if want == "" || email == "" || want != email {
		return usageResult{}, time.Time{}, fmt.Errorf("%w: the CLI is signed in as a different account than this credential", errAgyUsageUnavailable)
	}
	return result, readAt, err
}

// agyBinary finds Google's installed CLI. Service managers give the hub a short PATH, so the
// CLI's own install folder under the service user's home is tried when PATH has no agy.
func agyBinary() string {
	if p, err := exec.LookPath("agy"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", "agy")
		if st, errStat := os.Stat(p); errStat == nil && !st.IsDir() {
			return p
		}
	}
	return "agy"
}

// Only fixed agy arguments reach the remote shell. The operator supplies a trusted SSH host.
func runAgyCommand(ctx context.Context, host string, args ...string) ([]byte, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, agyBinary(), args...)
	if host != "" {
		sshArgs := []string{"-T", "-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oConnectTimeout=4", "--", host, `exec "$HOME/.local/bin/agy"`}
		cmd = exec.CommandContext(ctx, "ssh", append(sshArgs, args...)...)
	}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %v", errAgyUsageUnavailable, err)
	}
	return out.Bytes(), nil
}

func readAgyUsageFor(ctx context.Context, auth *coreauth.Auth, hosts map[string]string) (usageResult, time.Time, error) {
	result, at, err := agyUsage.readFor(ctx, auth)
	if !at.IsZero() {
		return result, at, err
	}
	if email := agyCredentialEmail(auth); email != "" {
		if host := strings.TrimSpace(hosts[email]); agySSHHostRe.MatchString(host) {
			reader, ok := agyRemote.Load(host)
			if !ok {
				reader, _ = agyRemote.LoadOrStore(host, newAgyUsageReader(host))
			}
			return reader.(*agyUsageReader).readFor(ctx, auth)
		}
	}
	return result, at, err
}

// read returns the cached reading while it is fresh enough, otherwise runs the CLI once.
// On failure it returns the last good reading only while younger than agyUsageMaxAge,
// together with the error, so the caller marks it stale. A failed run is not retried
// before agyUsageFloor either.
func (r *agyUsageReader) read(ctx context.Context) (usageResult, time.Time, error) {
	res, at, _, err := r.readAccount(ctx)
	return res, at, err
}

func (r *agyUsageReader) readAccount(ctx context.Context) (usageResult, time.Time, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if !r.attemptAt.IsZero() && now.Sub(r.attemptAt) < agyUsageFloor {
		return r.cachedAccount(now)
	}
	r.attemptAt = now
	ctx, cancel := context.WithTimeout(ctx, agyUsageTimeout)
	defer cancel()
	email := ""
	var err error
	if r.account != nil {
		email, err = r.account(ctx)
	}
	var raw []byte
	if err == nil {
		raw, err = r.run(ctx)
	}
	if err == nil && r.account != nil {
		var after string
		after, err = r.account(ctx)
		if err == nil && (email == "" || after != email) {
			err = fmt.Errorf("%w: the CLI account changed during the reading", errAgyUsageUnavailable)
		}
	}
	if err == nil {
		body := gjson.ParseBytes(raw)
		switch res := parseAntigravityUsage(body); {
		case !gjson.ValidBytes(raw) || !body.Get("command.data.groups").Exists():
			err = fmt.Errorf("%w: no allowance in output (signed out?)", errAgyUsageUnavailable)
		case len(res.windows) == 0 && agyWorkspaceSeat(body):
			err = errAgyWorkspaceSeat
		case len(res.windows) == 0:
			err = fmt.Errorf("%w: no allowance windows", errAgyUsageUnavailable)
		default:
			r.result, r.email, r.readAt, r.lastErr = res, email, now, nil
		}
	}
	if err != nil {
		r.lastErr = err
	}
	return r.cachedAccount(now)
}

func (r *agyUsageReader) cachedAccount(now time.Time) (usageResult, time.Time, string, error) {
	res, at, err := r.cached(now)
	if at.IsZero() {
		return res, at, "", err
	}
	return res, at, r.email, err
}

func (r *agyUsageReader) cached(now time.Time) (usageResult, time.Time, error) {
	if r.readAt.IsZero() || now.Sub(r.readAt) > agyUsageMaxAge {
		if r.lastErr == nil {
			return usageResult{}, time.Time{}, errAgyUsageUnavailable
		}
		return usageResult{}, time.Time{}, r.lastErr
	}
	return r.result, r.readAt, r.lastErr
}

// pollAntigravityUsage records one CLI reading on a credential. No token is read and
// nothing else is tried when the CLI fails: the windows stay as the last good read,
// marked stale, until they age out and the credential shows no allowance at all.
func pollAntigravityUsage(ctx context.Context, auth *coreauth.Auth, record usageRecord, now time.Time, hosts map[string]string) usageRecord {
	record.AttemptedAt = now
	result, readAt, err := readAgyUsageFor(ctx, auth, hosts)
	record.Source = agyUsageSource
	record.UsageAccount = ""
	if readAt.IsZero() {
		record.Plan, record.Windows, record.FetchedAt, record.Stale = "", nil, time.Time{}, false
	} else {
		record.Plan, record.Windows, record.FetchedAt = result.plan, result.windows, readAt
		record.UsageAccount = agyCredentialEmail(auth)
		record.Stale = err != nil
	}
	if err != nil {
		record.Error = err.Error()
		record.PollFailures++
		record.NextPollAt = now.Add(agyUsageFloor)
		return record
	}
	record.PollFailures, record.PollStopped, record.Error = 0, false, ""
	record.CredentialStamp = usageCredentialStamp(auth)
	return record
}
