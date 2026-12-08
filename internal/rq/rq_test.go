package rq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// a stand-in for rqlite: it answers what the module has to tell apart
func stub(t *testing.T) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var stmts []any
		_ = json.NewDecoder(r.Body).Decode(&stmts)
		first, _ := json.Marshal(stmts[0])
		switch {
		case strings.Contains(string(first), "LEADER"):
			_, _ = w.Write([]byte(`{"results":[],"error":"leadership transfer in progress"}`)) // 200 is not success
		case strings.Contains(string(first), "STATEMENT"):
			_, _ = w.Write([]byte(`{"results":[{"error":"no such table: x"}]}`))
		case strings.Contains(string(first), "HTTP500"):
			http.Error(w, "boom", 500)
		case strings.Contains(string(first), "JUNK"):
			_, _ = w.Write([]byte(`not json`))
		case strings.HasPrefix(r.URL.Path, "/db/query"):
			_, _ = w.Write([]byte(`{"results":[{"columns":["a","b","c"],"values":[["x",3,1],[null,0,0]]}]}`))
		default:
			_, _ = w.Write([]byte(`{"results":[{"rows_affected":2},{"rows_affected":5}]}`))
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL + "/")
}

func TestClient(t *testing.T) {
	c := stub(t)
	ctx := context.Background()
	n, err := c.Exec(ctx, true, S("INSERT 1"), S("INSERT 2", 1, "a"))
	if err != nil || len(n) != 2 || n[0] != 2 || n[1] != 5 {
		t.Fatalf("%v %v", n, err)
	}
	rows, err := c.Query(ctx, S("SELECT"))
	if err != nil || len(rows) != 2 || Str(rows[0][0]) != "x" || Int(rows[0][1]) != 3 || !Bool(rows[0][2]) || Str(rows[1][0]) != "" || Int(rows[1][1]) != 0 || Bool(rows[1][2]) {
		t.Fatalf("%v %v", rows, err)
	}
	if rows, err := c.QueryWeak(ctx, S("SELECT")); err != nil || len(rows) != 2 {
		t.Fatalf("weak: %v %v", rows, err)
	}
	if err := c.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"LEADER", "STATEMENT", "HTTP500", "JUNK"} {
		_, err := c.Exec(ctx, false, S(bad))
		if err == nil || !IsDB(err) || !strings.HasPrefix(err.Error(), "rqlite: ") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	// an address nobody listens on
	dead := New("http://127.0.0.1:1")
	if _, err := dead.Query(ctx, S("SELECT 1")); !IsDB(err) {
		t.Fatalf("%v", err)
	}
	if dead.Ready(ctx) == nil {
		t.Fatal("ready with no database")
	}
	if IsDB(context.Canceled) {
		t.Fatal("a cancelled context is not a failure of the database")
	}
	if Str(1.5) != "" || Int("x") != 0 {
		t.Fatal("a cell of another kind is the zero value")
	}
}

// An integer above 2^53 comes out of a query as it is in the database, and not as the nearest floating-point number.
func TestLargeIntegersStayExact(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"results":[{"values":[[9007199254740993, -9223372036854775808, 1.5, "7", null]]}]}`)
	}))
	defer srv.Close()
	rows, err := New(srv.URL).Query(context.Background(), S("SELECT 1"))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{9007199254740993, math.MinInt64, 1, 0, 0} {
		if got := Int(rows[0][i]); got != want {
			t.Errorf("cell %d: %d, want %d", i, got, want)
		}
	}
}

// A cell that is not what its column is (SQLite keeps what it is given) is an error and not a silent zero.
func TestWrongCellTypeIsAnError(t *testing.T) {
	for answer, ok := range map[string]bool{
		`{"types":["integer","text"],"values":[[1,"a"],[null,null]]}`: true,
		`{"types":["integer"],"values":[["12"]]}`:                     false,
		`{"types":["integer"],"values":[[1.5]]}`:                      false,
		`{"types":["text"],"values":[[7]]}`:                           false,
		`{"types":[""],"values":[[null]]}`:                            true,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"results":[`+answer+`]}`) }))
		_, err := New(srv.URL).Query(context.Background(), S("SELECT 1"))
		srv.Close()
		if (err == nil) != ok || (err != nil && !IsDB(err)) {
			t.Errorf("%s: %v", answer, err)
		}
	}
}

// A write is sent again only when the database surely did not run it: rqlite answered that it has no leader. Every other failure may come after a first try that the leader ran (rqlite's node
// tries at least twice by itself when it sends a call on), so it is not sent again. A read is sent again on any failure of the database, but not on an error of its statement. The answers are the
// words rqlite 10.5.1 gives (seen in TestRqliteLeaderIsKilled of cmd/blobgate).
func TestWhatIsSentAgain(t *testing.T) {
	for _, c := range []struct {
		name        string
		answer      func(w http.ResponseWriter)
		write, read bool // sent again
	}{
		{"no leader (503)", func(w http.ResponseWriter) { http.Error(w, "leader not found", http.StatusServiceUnavailable) }, true, true},
		{"the leader cannot be reached", func(w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"results":[],"error":"dial tcp 172.29.0.3:4002: connect: connection refused"}`)
		}, false, true},
		{"the name of the leader does not resolve", func(w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"results":[],"error":"dial tcp: lookup rq-1 on 127.0.0.11:53: server misbehaving"}`)
		}, false, true},
		{"not leader", func(w http.ResponseWriter) { _, _ = io.WriteString(w, `{"results":[],"error":"not leader"}`) }, false, true},
		{"leadership lost while committing", func(w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"results":[],"error":"leadership lost while committing log"}`)
		}, false, true},
		{"HTTP 500", func(w http.ResponseWriter) { http.Error(w, "boom", 500) }, false, true},
		{"an error of the statement", func(w http.ResponseWriter) {
			_, _ = io.WriteString(w, `{"results":[{"error":"UNIQUE constraint failed"}]}`)
		}, false, false},
	} {
		for _, read := range []bool{false, true} {
			want := c.write
			if read {
				want = c.read
			}
			t.Run(fmt.Sprintf("%s, read %v", c.name, read), func(t *testing.T) {
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Query().Get("timeout") != forwardTimeout {
						t.Errorf("the call gives rqlite no timeout: %s", r.URL)
					}
					if calls.Add(1) <= 2 {
						c.answer(w)
						return
					}
					if read {
						_, _ = io.WriteString(w, `{"results":[{"values":[[1]]}]}`)
					} else {
						_, _ = io.WriteString(w, `{"results":[{"rows_affected":1}]}`)
					}
				}))
				defer srv.Close()
				before := Retries()
				var err error
				if read {
					_, err = New(srv.URL).Query(context.Background(), S("SELECT 1"))
				} else {
					_, err = New(srv.URL).Exec(context.Background(), true, S("UPDATE t SET refs = refs + 1"))
				}
				if want {
					if err != nil || calls.Load() != 3 || Retries()-before != 2 {
						t.Fatalf("%v, %d calls, %d retries: want the third to go through", err, calls.Load(), Retries()-before)
					}
				} else if err == nil || !IsDB(err) || calls.Load() != 1 || Retries() != before {
					t.Fatalf("%v, %d calls: want one call and its error", err, calls.Load())
				}
			})
		}
	}
}

// A database that keeps having no leader is given up after RetryFor, and a cancelled call stops at once.
func TestRetriesEnd(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "leader not found", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	t0 := time.Now()
	_, err := New(srv.URL).Query(context.Background(), S("SELECT 1"))
	if took := time.Since(t0); err == nil || !IsDB(err) || took > RetryFor+time.Second || took < RetryFor-time.Second {
		t.Fatalf("%v after %v, want an error after about %v", err, took, RetryFor)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	t0 = time.Now()
	if _, err := New(srv.URL).Query(ctx, S("SELECT 1")); err == nil || time.Since(t0) > time.Second {
		t.Fatalf("%v after %v with a context that ended", err, time.Since(t0))
	}
}

// No connection could be made: nothing was sent, so it is sent again (here to an address that never answers, until RetryFor).
func TestNoConnectionIsNotRun(t *testing.T) {
	_, err := New("http://127.0.0.1:1").Exec(context.Background(), true, S("INSERT 1"))
	if err == nil || !IsDB(err) {
		t.Fatal(err)
	}
	if !notRun(&Error{"HTTP 503: leader not found"}) || notRun(context.Canceled) || notRun(&Error{"dial tcp 10.0.0.3:4002: connect: connection refused"}) {
		t.Fatal("notRun")
	}
}
