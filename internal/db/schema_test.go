package db

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zystem/blobgate/internal/rq"
	"github.com/zystem/blobgate/internal/rqtest"
)

// Migrate through a relay that sends every ALTER TABLE twice and gives back the answer of the second, which is what rqlite does when its node sends a call on to the leader and the first try
// loses its answer (the second is refused: "duplicate column name"). The migration must go through, and the columns must be there once.
func TestMigrateWhenAnAlterIsAppliedTwice(t *testing.T) {
	base := os.Getenv("BLOBGATE_RQLITE_URL")
	if base == "" {
		t.Skip("BLOBGATE_RQLITE_URL is not set")
	}
	if n, err := rqtest.Size(base); err != nil || n < 2 {
		t.Fatalf("BLOBGATE_RQLITE_URL must be a cluster of at least two rqlite nodes: it says %d nodes (%v); start one with go run ./tools/rqcluster", n, err)
	}
	twice := 0
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		send := func() (int, []byte) {
			out, err := http.Post(base+req.URL.RequestURI(), "application/json", bytes.NewReader(body))
			if err != nil {
				return http.StatusBadGateway, []byte(err.Error())
			}
			defer out.Body.Close()
			data, _ := io.ReadAll(out.Body)
			return out.StatusCode, data
		}
		code, data := send()
		if strings.HasPrefix(req.URL.Path, "/db/execute") && bytes.Contains(body, []byte("ALTER TABLE")) {
			twice++
			code, data = send()
		}
		w.WriteHeader(code)
		_, _ = w.Write(data)
	}))
	defer relay.Close()
	direct, ctx := rq.New(base), context.Background()
	for _, tb := range []string{"storage_stores", "storage_objects", "storage_repair", "storage_parts", "storage_uploads", "storage_lease", "storage_quotas", "storage_sets"} {
		if _, err := direct.Exec(ctx, false, rq.S("DROP TABLE IF EXISTS "+tb)); err != nil {
			t.Fatal(err)
		}
	}
	if err := Migrate(ctx, rq.New(relay.URL)); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if twice == 0 {
		t.Fatal("the relay saw no ALTER TABLE: the test does not test what it says")
	}
	if err := Migrate(ctx, direct); err != nil {
		t.Fatalf("Migrate again: %v", err)
	}
}
