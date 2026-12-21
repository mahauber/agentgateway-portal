package intake

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	tokenIDLength = 12
	reloadEvery   = 10 * time.Second
)

// Tokens holds the SHA-256 hashes of the bearer tokens that gateways send, read from a folder with
// one file per gateway, named after it, each line one hash in lowercase hex: the layout of a
// mounted Secret whose keys are gateway names. Start reads the folder again every ten seconds, so
// a changed Secret takes effect without a restart. Create it with LoadTokens.
type Tokens struct {
	dir      string
	gateways []string
	log      *slog.Logger
	compare  func(x, y []byte) int
	current  atomic.Pointer[[]tokenHash]
	lastErr  string
}

type tokenHash struct {
	sum        [sha256.Size]byte
	credential Credential
}

// LoadTokens reads the hashes in dir; every file must be named after one of gateways. It fails
// on a file of any other name, a line that is not a SHA-256 hash in lowercase hex, and a hash that
// appears twice.
func LoadTokens(dir string, gateways []string, log *slog.Logger) (*Tokens, error) {
	t := &Tokens{dir: dir, gateways: slices.Clone(gateways), log: log, compare: subtle.ConstantTimeCompare}

	hashes, err := t.read()
	if err != nil {
		return nil, err
	}

	t.current.Store(&hashes)

	return t, nil
}

// Verify returns the credential of token when its hash is one of the loaded ones. It compares the
// hash with every loaded hash in constant time.
func (t *Tokens) Verify(token string) (Credential, bool) {
	sum := sha256.Sum256([]byte(token))

	var (
		found Credential
		ok    bool
	)

	for _, h := range *t.current.Load() {
		if t.compare(sum[:], h.sum[:]) == 1 {
			found, ok = h.credential, true
		}
	}

	return found, ok
}

// Credentials lists the credentials of the loaded hashes.
func (t *Tokens) Credentials() []Credential {
	hashes := *t.current.Load()
	out := make([]Credential, 0, len(hashes))

	for _, h := range hashes {
		out = append(out, h.credential)
	}

	return out
}

// Counts returns the number of loaded hashes of every configured gateway, 0 for one without.
func (t *Tokens) Counts() map[string]int {
	out := make(map[string]int, len(t.gateways))
	for _, g := range t.gateways {
		out[g] = 0
	}

	for _, h := range *t.current.Load() {
		out[h.credential.Name]++
	}

	return out
}

// Reload reads the folder again and takes its hashes when they are valid and leave every gateway
// that had a hash with at least one; otherwise it keeps the previous ones and returns the problem.
// Removing a gateway's last hash takes a restart.
func (t *Tokens) Reload() error {
	hashes, err := t.read()
	if err != nil {
		return err
	}

	left := map[string]bool{}
	for _, h := range hashes {
		left[h.credential.Name] = true
	}

	var emptied []string

	for _, h := range *t.current.Load() {
		if !left[h.credential.Name] && !slices.Contains(emptied, h.credential.Name) {
			emptied = append(emptied, h.credential.Name)
		}
	}

	if len(emptied) > 0 {
		slices.Sort(emptied)

		return fmt.Errorf("token hashes: the Secret holds no hash for %s any more; restart the pods to remove a gateway's last token", strings.Join(emptied, ", "))
	}

	t.current.Store(&hashes)

	return nil
}

// Start reloads the hashes every ten seconds until ctx ends, logging a problem once until it
// changes. It runs on every replica.
func (t *Tokens) Start(ctx context.Context) error {
	tick := time.NewTicker(reloadEvery)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			t.reloadLogged(ctx)
		}
	}
}

// NeedLeaderElection is false: every replica checks credentials.
func (t *Tokens) NeedLeaderElection() bool {
	return false
}

func (t *Tokens) reloadLogged(ctx context.Context) {
	before := len(*t.current.Load())

	err := t.Reload()

	switch {
	case err != nil && err.Error() != t.lastErr:
		t.lastErr = err.Error()
		t.log.WarnContext(ctx, "token hashes not reloaded; keeping the previous ones", "error", err)
	case err == nil && t.lastErr != "":
		t.lastErr = ""
		t.log.InfoContext(ctx, "token hashes reloaded", "hashes", len(*t.current.Load()))
	case err == nil && before != len(*t.current.Load()):
		t.log.InfoContext(ctx, "token hashes reloaded", "hashes", len(*t.current.Load()))
	}
}

func (t *Tokens) read() ([]tokenHash, error) {
	root, err := os.OpenRoot(t.dir)
	if err != nil {
		return nil, fmt.Errorf("token hashes: %w", err)
	}
	defer func() { _ = root.Close() }()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("token hashes: %w", err)
	}

	var (
		out  []tokenHash
		errs []error
	)

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}

		if !slices.Contains(t.gateways, name) {
			errs = append(errs, fmt.Errorf("token hashes: file %q names no configured gateway", name))

			continue
		}

		b, err := fs.ReadFile(root.FS(), name)
		if err != nil {
			errs = append(errs, fmt.Errorf("token hashes: %s: %w", name, err))

			continue
		}

		hashes, err := parseHashes(name, string(b))
		if err != nil {
			errs = append(errs, err)

			continue
		}

		out = append(out, hashes...)
	}

	if err := duplicates(out); err != nil {
		errs = append(errs, err)
	}

	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	return out, nil
}

func parseHashes(gateway, text string) ([]tokenHash, error) {
	var out []tokenHash

	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		raw, err := hex.DecodeString(line)
		if err != nil || len(raw) != sha256.Size || line != strings.ToLower(line) {
			return nil, fmt.Errorf("token hashes: %s line %d: not a SHA-256 hash in lowercase hex", gateway, i+1)
		}

		var h tokenHash

		copy(h.sum[:], raw)
		h.credential = Credential{Kind: KindToken, Name: gateway, ID: line[:tokenIDLength], Gateways: []string{gateway}}
		out = append(out, h)
	}

	return out, nil
}

func duplicates(hashes []tokenHash) error {
	seen := map[[sha256.Size]byte]string{}

	for _, h := range hashes {
		if other, ok := seen[h.sum]; ok {
			return fmt.Errorf("token hashes: hash %s of %s is also one of %s", h.credential.ID, h.credential.Name, other)
		}

		seen[h.sum] = h.credential.Name
	}

	return nil
}
