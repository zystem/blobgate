package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"github.com/zystem/blobgate/internal/store"
)

// stallDAV is a WebDAV server that, while stalled, takes connections and requests and answers nothing: what a server that lost its power looks like to the module.
type stallDAV struct {
	stalled atomic.Bool
	url     string
	dir     string
}

func startStallDAV(t *testing.T) *stallDAV {
	t.Helper()
	d := &stallDAV{dir: t.TempDir()}
	h := &webdav.Handler{FileSystem: webdav.Dir(d.dir), LockSystem: webdav.NewMemLS()}
	done := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.stalled.Load() {
			select {
			case <-done:
			case <-r.Context().Done():
			}
			return
		}
		h.ServeHTTP(w, r)
	}))
	d.url = srv.URL
	t.Cleanup(func() { once.Do(func() { close(done) }); srv.CloseClientConnections(); srv.Close() })
	return d
}

// A node that goes silent is waited for once. After that, writes, overwrites, deletes and reads go on without it, also when NodeBackoff is over (it is asked in the background and no caller
// pays its timeout again); when it answers again it takes writes as before.
func TestSilentNodeIsWaitedForOnce(t *testing.T) {
	t.Cleanup(store.SetNodeTimeout(2 * time.Second))
	t.Cleanup(store.SetNodeBackoff(7 * time.Second))
	dav := startStallDAV(t)
	r := newRig(t, nil)
	if code, d := r.admin("PUT", "/v1/admin/stores/main", map[string]any{"kind": "mirror", "default": true, "min_acks": 1,
		"nodes": []any{map[string]any{"remote": ":webdav,url='" + dav.url + "':"}, map[string]any{"remote": ":local:" + r.nodes[0]}}}); code != 200 {
		t.Fatalf("register: %d %s", code, d)
	}
	quick := func(what string, f func() int) {
		t.Helper()
		t0 := time.Now()
		if code := f(); code != 200 {
			t.Fatalf("%s: %d", what, code)
		}
		if took := time.Since(t0); took > time.Second {
			t.Errorf("%s took %v with a node that had failed already", what, took.Round(100*time.Millisecond))
		}
	}
	put := func(k string) func() int {
		return func() int { code, _ := r.put(k, pattern(100_000)); return code }
	}
	if code, d := r.put("kept", pattern(100_000)); code != 200 {
		t.Fatalf("%d %s", code, d)
	}
	dav.stalled.Store(true)
	if code, d := r.put("first", pattern(100_000)); code != 200 { // this one meets the failure and waits StragglerGrace for it
		t.Fatalf("%d %s", code, d)
	}
	time.Sleep(3 * time.Second) // past NodeTimeout: nothing that was asked of the node is still going on; inside NodeBackoff
	quick("a write inside the backoff", put("b"))
	time.Sleep(store.NodeBackoff())
	quick("the first write after the backoff", put("c"))
	quick("a second one", put("d"))
	quick("an overwrite", put("kept"))
	quick("a delete", func() int { code, _, _ := r.core("DELETE", "/v1/stores/main/objects/b", "", nil, nil); return code })
	quick("a read", func() int {
		code, _ := r.get("c", 0, 99_999)
		if code == 206 {
			return 200
		}
		return code
	})
	if n := r.dbCount("storage_repair"); n == 0 {
		t.Error("nothing was queued for the node that is away")
	}

	dav.stalled.Store(false)
	m, err := r.s.Reg.Load(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	// the node is asked when a call comes after its time is over
	deadline := time.Now().Add(30 * time.Second)
	for i := 0; ; i++ {
		before := len(files(dav.dir))
		k := "back" + string(rune('a'+i%26))
		if code, d := r.put(k, pattern(100_000)); code != 200 {
			t.Fatalf("%d %s", code, d)
		}
		if len(files(dav.dir)) > before {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the node answers again and takes no write (store %s)", m.Name)
		}
		time.Sleep(time.Second)
	}
}

// The first write after a node went silent is answered once min_acks nodes have the block, not after the silent node's whole timeout (33 s with the default of 30, on a real network,
// 2026-11-29): the node is left behind, its copy is queued, and the next writes leave it out while its write is still going on.
func TestSilentNodeIsLeftBehind(t *testing.T) {
	t.Cleanup(store.SetNodeTimeout(30 * time.Second)) // the default: the write must not wait for it
	dav := startStallDAV(t)
	r := newRig(t, nil)
	if code, d := r.admin("PUT", "/v1/admin/stores/main", map[string]any{"kind": "mirror", "default": true, "min_acks": 1,
		"nodes": []any{map[string]any{"remote": ":webdav,url='" + dav.url + "':"}, map[string]any{"remote": ":local:" + r.nodes[0]}}}); code != 200 {
		t.Fatalf("register: %d %s", code, d)
	}
	if code, d := r.put("kept", pattern(100_000)); code != 200 {
		t.Fatalf("%d %s", code, d)
	}
	dav.stalled.Store(true)
	for _, c := range []struct {
		key  string
		size int
		max  time.Duration
	}{
		{"first", 100_000, store.StragglerGrace + 2*time.Second}, // meets the silent node: waits StragglerGrace, not the timeout
		{"second", 100_000, time.Second},                         // the node is still behind: left out
		{"large", 6 << 20, time.Second + store.StragglerGrace},   // more than the lanes and the pipe hold
	} {
		t0 := time.Now()
		if code, d := r.put(c.key, pattern(c.size)); code != 200 {
			t.Fatalf("%s: %d %s", c.key, code, d)
		}
		if took := time.Since(t0); took > c.max {
			t.Errorf("%s took %v (at most %v)", c.key, took.Round(100*time.Millisecond), c.max)
		}
		t0 = time.Now()
		if code, d := r.get(c.key, 0, c.size-1); code != 206 && code != 200 || len(d) != c.size {
			t.Errorf("read %s back: %d, %d bytes", c.key, code, len(d))
		}
		if took := time.Since(t0); took > time.Second {
			t.Errorf("reading %s back took %v: the silent node was asked first", c.key, took.Round(100*time.Millisecond))
		}
	}
	if n := r.dbCount("storage_repair"); n < 3 {
		t.Errorf("%d copies queued for the node that is away, want one for each write", n)
	}
}

// The probe of the status page leaves out a node that missed ProbeDownAfter probes: the next write does not meet it at all.
func TestProbeLeavesOutASilentNode(t *testing.T) {
	t.Cleanup(store.SetNodeTimeout(30 * time.Second))
	t.Cleanup(store.SetNodeBackoff(time.Minute)) // the node stays left out for the length of the test
	dav := startStallDAV(t)
	r := newRig(t, nil)
	if code, d := r.admin("PUT", "/v1/admin/stores/main", map[string]any{"kind": "mirror", "default": true, "min_acks": 1,
		"nodes": []any{map[string]any{"remote": ":webdav,url='" + dav.url + "':"}, map[string]any{"remote": ":local:" + r.nodes[0]}}}); code != 200 {
		t.Fatalf("register: %d %s", code, d)
	}
	ctx := context.Background()
	r.s.ProbeOnce(ctx)
	dav.stalled.Store(true)
	for i := 0; i < store.ProbeDownAfter; i++ {
		r.s.ProbeOnce(ctx)
	}
	t0 := time.Now()
	if code, d := r.put("after", pattern(100_000)); code != 200 {
		t.Fatalf("%d %s", code, d)
	}
	if took := time.Since(t0); took > time.Second {
		t.Errorf("the write took %v: the probe did not leave the node out", took.Round(100*time.Millisecond))
	}
	if n := r.dbCount("storage_repair"); n != 1 {
		t.Errorf("%d copies queued, want 1", n)
	}
	// it answers again: the next probe takes it back
	dav.stalled.Store(false)
	r.s.ProbeOnce(ctx)
	before := len(files(dav.dir))
	if code, d := r.put("back", pattern(100_000)); code != 200 {
		t.Fatalf("%d %s", code, d)
	}
	if len(files(dav.dir)) <= before {
		t.Error("the node answers the probe again and takes no write")
	}
}
