package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zystem/blobgate/internal/db"
	"github.com/zystem/blobgate/internal/hsmgate"
	"github.com/zystem/blobgate/internal/rq"
	"github.com/zystem/blobgate/internal/seal"
	"github.com/zystem/blobgate/internal/store"
)

func rowsEnv(t *testing.T, url string) {
	t.Helper()
	clearSealEnv(t)
	t.Setenv("BLOBGATE_SEAL_MODE", "hsmgate-rows")
	t.Setenv("BLOBGATE_HSMGATE_URL", url)
	t.Setenv("BLOBGATE_HSMGATE_KEY", "k")
}

func TestBuildSealerInRowsMode(t *testing.T) {
	stub := stubHsmgate(t)
	ctx := context.Background()
	rowsEnv(t, stub.URL)
	s, err := buildSealer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := s.Seal(ctx, "main", `{"s3_secret":"x"}`)
	if err != nil || !strings.HasPrefix(sealed, "vault:v1:") || strings.Contains(sealed, "s3_secret") {
		t.Fatalf("Seal: %q %v", sealed, err)
	}
	if plain, err := s.Open(ctx, "main", sealed); err != nil || plain != `{"s3_secret":"x"}` {
		t.Fatalf("Open: %q %v", plain, err)
	}
	// the name of the store is part of the context: a row copied to another store does not open
	if _, err := s.Open(ctx, "other", sealed); !errors.Is(err, seal.ErrOpen) {
		t.Errorf("a row of another store opened: %v", err)
	}
	// a row sealed with a key of the program is refused with words that say what to do, until the key is given
	local, _ := seal.Seal(seal.Key("0123456789abcdef0123"), "main", "{}")
	if _, err := s.Open(ctx, "main", local); err == nil || !strings.Contains(err.Error(), "BLOBGATE_SEAL_KEY") {
		t.Errorf("a row of the key of the program, with no key: %v", err)
	}
	t.Setenv("BLOBGATE_SEAL_KEY", "0123456789abcdef0123")
	s, err = buildSealer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := s.Open(ctx, "main", local); err != nil || plain != "{}" {
		t.Errorf("a row of the key of the program, with the key: %q %v", plain, err)
	}
	// another prefix of the context makes another ciphertext that the first does not open
	t.Setenv("BLOBGATE_HSMGATE_STORE_CONTEXT", "elsewhere/")
	s2, err := buildSealer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Open(ctx, "main", sealed); err == nil {
		t.Error("a row opened with another prefix of the context")
	}
}

func TestBuildSealerInRowsModeRefusesWhatContradicts(t *testing.T) {
	stub := stubHsmgate(t)
	ctx := context.Background()
	for name, set := range map[string]map[string]string{
		"a sealed key":        {"BLOBGATE_SEAL_KEY_SEALED": "vault:v1:x"},
		"a short key":         {"BLOBGATE_SEAL_KEY": "short"},
		"no address":          {"BLOBGATE_HSMGATE_URL": ""},
		"no key of hsmgate":   {"BLOBGATE_HSMGATE_KEY": ""},
		"a certificate named": {"BLOBGATE_HSMGATE_URL": "https://127.0.0.1:1"},
	} {
		rowsEnv(t, stub.URL)
		for k, v := range set {
			t.Setenv(k, v)
		}
		if _, err := buildSealer(ctx); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRowsModeStopsAtStartWhenHsmgateRefuses(t *testing.T) {
	var status atomic.Int32
	stub := stubHsmgateWith(t, func(w http.ResponseWriter, r *http.Request) bool {
		if s := int(status.Load()); s != 0 {
			if s == 503 {
				w.Header().Set("X-Hsmgate-Retryable", "true")
			} else {
				w.Header().Set("X-Hsmgate-Retryable", "false")
			}
			w.WriteHeader(s)
			_, _ = w.Write([]byte(`{"errors":["no"]}`))
			return true
		}
		return false
	})
	rowsEnv(t, stub.URL)
	status.Store(403) // the policy of hsmgate does not allow this client: final
	_, err := buildSealer(context.Background())
	if err == nil || hsmgate.Transient(err) || errors.Is(err, seal.ErrUnavailable) || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a refusal that hsmgate calls final: %v", err)
	}
	status.Store(503) // locked: waiting can cure it
	_, err = buildSealer(context.Background())
	if !errors.Is(err, seal.ErrUnavailable) {
		t.Fatalf("a locked hsmgate: %v", err)
	}
}

// a registry that has hsmgate seal the rows: the row in the database is `vault:v1:`, a store loads, and a hsmgate that does not answer gives seal_unavailable at once, without asking again for a few seconds
func TestRegistryWithRowsSealedByHsmgate(t *testing.T) {
	rqURL := startRqlite(t)
	var down, calls atomic.Int32
	var big atomic.Bool
	stub := stubHsmgateWith(t, func(w http.ResponseWriter, r *http.Request) bool {
		calls.Add(1)
		if down.Load() != 0 {
			w.Header().Set("X-Hsmgate-Retryable", "true")
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"errors":["locked"]}`))
			return true
		}
		if big.Load() && strings.Contains(r.URL.Path, "/encrypt/") {
			w.WriteHeader(413)
			_, _ = w.Write([]byte(`{"errors":["too large"]}`))
			return true
		}
		return false
	})
	ctx := context.Background()
	c := rq.New(rqURL)
	if err := db.Migrate(ctx, c); err != nil {
		t.Fatal(err)
	}
	rowsEnv(t, stub.URL)
	s, err := buildSealer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	reg := store.NewRegistryWith(c, s)
	cfg := store.Config{Kind: "mirror", Nodes: []store.NodeSpec{{Backend: "local", Path: filepath.Join(t.TempDir(), "n1")}}}
	if why, err := reg.Save(ctx, "main", cfg, store.Secrets{}, true, 1); why != "" || err != nil {
		t.Fatalf("Save: %q %v", why, err)
	}
	rows, err := c.Query(ctx, rq.S("SELECT secret FROM storage_stores WHERE name = 'main'"))
	if err != nil || len(rows) != 1 || seal.FormatOf(rq.Str(rows[0][0])) != seal.FormatHsmgate {
		t.Fatalf("the row: %v %v", rows, err)
	}
	if m, err := reg.Load(ctx, "main"); err != nil || m == nil {
		t.Fatalf("Load: %v", err)
	}
	// a registry that has not opened the store yet, and hsmgate down
	reg2 := store.NewRegistryWith(c, s)
	down.Store(1)
	before := calls.Load()
	_, err = reg2.Load(ctx, "main")
	if !errors.Is(err, store.ErrSealUnavailable) {
		t.Fatalf("Load with hsmgate down: %v", err)
	}
	mid := calls.Load()
	if mid == before {
		t.Fatal("hsmgate was not asked")
	}
	if _, err := reg2.Load(ctx, "main"); !errors.Is(err, store.ErrSealUnavailable) || calls.Load() != mid {
		t.Fatalf("the second Load asked hsmgate again at once (%d calls) or gave another answer: %v", calls.Load()-mid, err)
	}
	// hsmgate is back; after the pause the store opens
	down.Store(0)
	time.Sleep(store.SealRetryAfter + 200*time.Millisecond)
	if m, err := reg2.Load(ctx, "main"); err != nil || m == nil {
		t.Fatalf("Load after hsmgate came back: %v", err)
	}
	// a secret that hsmgate will not take: the save says why, in words, and the row stays as it was
	big.Store(true)
	why, err := reg.Save(ctx, "main", cfg, store.Secrets{S3Secret: "x"}, false, 2)
	if err != nil || !strings.Contains(why, "larger than hsmgate takes") {
		t.Fatalf("Save of secrets that are too large: %q %v", why, err)
	}
}

func TestResealMovesTheRowsBothWays(t *testing.T) {
	rqURL := startRqlite(t)
	stub := stubHsmgate(t)
	ctx := context.Background()
	c := rq.New(rqURL)
	if err := db.Migrate(ctx, c); err != nil {
		t.Fatal(err)
	}
	keys := seal.Key("0123456789abcdef0123")
	reg := store.NewRegistry(c, keys)
	for _, n := range []string{"alpha", "beta"} {
		cfg := store.Config{Kind: "mirror", Nodes: []store.NodeSpec{{Backend: "local", Path: filepath.Join(t.TempDir(), n)}}}
		if why, err := reg.Save(ctx, n, cfg, store.Secrets{}, n == "alpha", 1); why != "" || err != nil {
			t.Fatalf("Save %s: %q %v", n, why, err)
		}
	}
	formats := func() string {
		rows, err := c.Query(ctx, rq.S("SELECT name, secret FROM storage_stores ORDER BY name"))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, rq.Str(r[0])+"="+seal.FormatOf(rq.Str(r[1])))
		}
		return strings.Join(out, " ")
	}
	if got := formats(); got != "alpha=local beta=local" {
		t.Fatalf("before: %s", got)
	}
	rowsEnv(t, stub.URL)
	t.Setenv("BLOBGATE_RQLITE_URL", rqURL)
	t.Setenv("BLOBGATE_SEAL_KEY", "0123456789abcdef0123")

	out, code := capture(t, func() int { return storesCommand([]string{"reseal", "-to", "hsmgate-rows", "-dry-run"}) })
	if code != 0 || !strings.Contains(out, "2 to reseal") || formats() != "alpha=local beta=local" {
		t.Fatalf("dry run: %d %s (%s)", code, out, formats())
	}
	out, code = capture(t, func() int { return storesCommand([]string{"reseal", "-to", "hsmgate-rows"}) })
	if code != 0 || !strings.Contains(out, "2 resealed") || formats() != "alpha=hsmgate beta=hsmgate" {
		t.Fatalf("to hsmgate: %d %s (%s)", code, out, formats())
	}
	// the program in the mode rows, with no key of its own, loads both
	t.Setenv("BLOBGATE_SEAL_KEY", "")
	s, err := buildSealer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rr := store.NewRegistryWith(c, s)
	for _, n := range []string{"alpha", "beta"} {
		if m, err := rr.Load(ctx, n); err != nil || m == nil {
			t.Fatalf("Load %s from hsmgate rows: %v", n, err)
		}
	}
	// again: nothing to do
	t.Setenv("BLOBGATE_SEAL_KEY", "0123456789abcdef0123")
	out, code = capture(t, func() int { return storesCommand([]string{"reseal", "-to", "hsmgate-rows"}) })
	if code != 0 || !strings.Contains(out, "0 resealed, 2 already") {
		t.Fatalf("again: %d %s", code, out)
	}
	// and back
	out, code = capture(t, func() int { return storesCommand([]string{"reseal", "-to", "local"}) })
	if code != 0 || !strings.Contains(out, "2 resealed") || formats() != "alpha=local beta=local" {
		t.Fatalf("to local: %d %s (%s)", code, out, formats())
	}
	if m, err := store.NewRegistry(c, keys).Load(ctx, "beta"); err != nil || m == nil {
		t.Fatalf("Load with the key of the program after the way back: %v", err)
	}
	// rows that are in hsmgate cannot be moved to local with no key of the program, and the command says so and writes nothing
	capture(t, func() int { return storesCommand([]string{"reseal", "-to", "hsmgate-rows"}) })
	t.Setenv("BLOBGATE_SEAL_KEY", "")
	out, code = capture(t, func() int { return storesCommand([]string{"reseal", "-to", "local"}) })
	if code != 1 || !strings.Contains(out, "the key of the program") || formats() != "alpha=hsmgate beta=hsmgate" {
		t.Fatalf("to local without a key: %d %s (%s)", code, out, formats())
	}
	if _, code := capture(t, func() int { return storesCommand([]string{"reseal", "-to", "elsewhere"}) }); code != 2 {
		t.Errorf("an unknown target: %d", code)
	}
}
