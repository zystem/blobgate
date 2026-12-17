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
	// A cluster of its own (two nodes, never one): the tables are dropped and made again here, and the other packages that share BLOBGATE_RQLITE_URL drop and make theirs at the same time.
	if os.Getenv("BLOBGATE_DOCKER_TESTS") != "1" {
		t.Skip("BLOBGATE_DOCKER_TESTS=1 runs the tests with a real rqlite")
	}
	cl, err := rqtest.Start(rqtest.Options{Nodes: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cl.Close)
	base := cl.URL
	twice := 0
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		send := func() (int, []byte) {
			out, err := http.Post(base+req.URL.RequestURI(), "application/json", bytes.NewReader(body)) //nolint:gosec // test: the address is the test's own server
			if err != nil {
				return http.StatusBadGateway, []byte(err.Error())
			}
			defer func() { _ = out.Body.Close() }()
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
