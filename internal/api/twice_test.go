package api

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zystem/blobgate/internal/rq"
)

// twiceDB puts between the server and rqlite a relay that sends the transaction which fixes an object twice and gives the server the answer of the second: what rqlite does when its node sends a
// call on to the leader and the first try loses its answer (cluster.Client.retry in rqlite 10.5.1 tries at least twice). The first try is applied; the second is refused, because the upload row
// that its guard asks for is gone.
func twiceDB(t *testing.T, r *rig) {
	t.Helper()
	base := os.Getenv("BLOBGATE_RQLITE_URL")
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		send := func() (*http.Response, []byte) {
			out, err := http.Post(base+req.URL.RequestURI(), "application/json", bytes.NewReader(body)) //nolint:gosec // test: the address is the test's own server
			if err != nil {
				t.Errorf("relay: %v", err)
				return nil, nil
			}
			defer func() { _ = out.Body.Close() }()
			data, _ := io.ReadAll(out.Body)
			return out, data
		}
		resp, data := send()
		if strings.HasPrefix(req.URL.Path, "/db/execute") && bytes.Contains(body, []byte("INSERT INTO storage_objects")) {
			resp, data = send()
		}
		if resp == nil {
			http.Error(w, "relay", http.StatusBadGateway)
			return
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(data)
	}))
	t.Cleanup(relay.Close)
	r.s.DB = rq.New(relay.URL)
}

// A write whose commit was applied by a first try and refused by a second keeps its object: it is not answered 200 (that is not known) nor 404, and its blocks are not removed. Up to 0.16.0
// the refusal (no upload row) made the write remove the blocks of the object it had just fixed.
func TestACommitAppliedTwiceKeepsTheObject(t *testing.T) {
	for name, set := range map[string]func(r *rig){
		"plain": func(r *rig) { r.mirror(0) },
		"dedup": func(r *rig) { r.dedupStore("tenant", 0, "a-long-random-text-of-at-least-16-characters") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nil)
			set(r)
			twiceDB(t, r)
			body := pattern(100_000)
			if code, d := r.put("acme/a", body); code != 503 {
				t.Errorf("the write: %d %s, want 503 (whether it was fixed is not known to it)", code, d)
			}
			code, got := r.get("acme/a", 0, len(body)-1)
			if (code != 200 && code != 206) || !bytes.Equal(got, body) {
				t.Fatalf("the object the first try fixed: %d, %d bytes", code, len(got))
			}
			for i, n := range r.nodes {
				if len(files(n)) != 1 {
					t.Errorf("node %d holds %v, want the block of the object", i+1, files(n))
				}
			}
		})
	}
}
