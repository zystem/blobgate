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
	old, oldB := store.NodeTimeout, store.NodeBackoff
	store.NodeTimeout, store.NodeBackoff = 2*time.Second, 7*time.Second
	t.Cleanup(func() { store.NodeTimeout, store.NodeBackoff = old, oldB })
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
	if code, d := r.put("first", pattern(100_000)); code != 200 { // this one meets the failure and waits for it
		t.Fatalf("%d %s", code, d)
	}
	time.Sleep(3 * time.Second) // past NodeTimeout: nothing that was asked of the node is still going on; inside NodeBackoff
	quick("a write inside the backoff", put("b"))
	time.Sleep(store.NodeBackoff)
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
