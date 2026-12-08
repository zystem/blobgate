package main

// The program over a cluster of three rqlite nodes whose leader is killed and started again, under writes and reads of two replicas. BLOBGATE_DOCKER_TESTS=1 runs it.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zystem/blobgate/internal/rq"
	"github.com/zystem/blobgate/internal/rqtest"
)

// One write of the load: when it was sent, when it was answered, and the answer.
type outcome struct {
	start, at time.Time
	code      int
}

// The leader of rqlite is killed under writes and reads of two replicas, and started again later.
//
// What is required: no answer but 200 or 503 (a write that the database could not take is refused, never acknowledged and lost); every acknowledged object reads back whole through both replicas
// afterwards; an object whose write was refused is either absent or whole; both replicas answer /readyz at the end; of the writes sent one by one after the kill, one succeeds within rq.RetryFor and 5 s
// (an election and the retry); no write takes longer than rq.CallTimeout and rq.RetryFor and 2 s; the killed node comes back into the cluster.
//
// Run on 2026-12-09 before the change of internal/rq that came with this test: the writes that were open at the kill waited 15 s (the timeout of the client then) and were refused, and the
// writes in the first 2 s were refused (rqlite: the leader could not be reached). With it: docs/status.md.
func TestRqliteLeaderIsKilled(t *testing.T) {
	if os.Getenv("BLOBGATE_DOCKER_TESTS") != "1" {
		t.Skip("BLOBGATE_DOCKER_TESTS=1 runs the tests of the program as a process")
	}
	rc, err := rqtest.Start(rqtest.Options{Nodes: 3, Disk: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(rc.Close)
	url := rc.URL
	dir := t.TempDir()
	n1, n2 := filepath.Join(dir, "n1"), filepath.Join(dir, "n2")
	env := []string{"BLOBGATE_LEASE_SECONDS=4", "BLOBGATE_REPAIR_SECONDS=1", "BLOBGATE_REPAIR_RETRY_SECONDS=1"}
	a := startModule(t, url, env...)
	a.register(t, n1, n2)
	b := startModule(t, url, env...)
	reps := []*proc{a, b}

	var (
		mu       sync.Mutex
		sent     = map[string][]byte{} // every key a write was tried for, with its bytes
		acked    = map[string]bool{}
		outcomes []outcome
		probes   []outcome // the writes sent one by one after the kill, each on its own, not after another write that may be waiting
		bad      []string
	)
	write := func(p *proc, key string, body []byte, into *[]outcome) int {
		mu.Lock()
		sent[key] = body
		mu.Unlock()
		t0 := time.Now()
		code, d := p.call("PUT", "/v1/stores/main/objects/"+key, "", map[string]string{"X-Content-SHA256": sha(body)}, body)
		mu.Lock()
		defer mu.Unlock()
		*into = append(*into, outcome{t0, time.Now(), code})
		switch code {
		case 200:
			acked[key] = true
		case 503:
		default:
			bad = append(bad, fmt.Sprintf("PUT %s: %d %.200s", key, code, d))
		}
		return code
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				p := reps[(w+i)%2]
				code := write(p, fmt.Sprintf("acme/w%d-%d", w, i), bytes.Repeat([]byte{byte('a' + w)}, 20_000+i), &outcomes)
				if i > 0 && code == 200 {
					prev := fmt.Sprintf("acme/w%d-%d", w, i-1)
					mu.Lock()
					pb, ok := sent[prev]
					was := acked[prev]
					mu.Unlock()
					if ok && was {
						rc, rd := reps[(w+i+1)%2].call("GET", "/v1/stores/main/objects/"+prev, "", nil, nil)
						if rc != 200 && rc != 503 || rc == 200 && !bytes.Equal(rd, pb) {
							mu.Lock()
							bad = append(bad, fmt.Sprintf("GET %s: %d, %d bytes", prev, rc, len(rd)))
							mu.Unlock()
						}
					}
				}
				time.Sleep(20 * time.Millisecond)
			}
		}(w)
	}

	time.Sleep(4 * time.Second)
	leader := rc.Leader()
	if leader == "" {
		t.Fatal("no leader before the kill")
	}
	killed := time.Now()
	if err := rc.Kill(leader); err != nil {
		t.Fatal(err)
	}
	t.Logf("killed the leader %s", leader)
	wg.Add(1)
	go func() { // a write every 200 ms for 10 s
		defer wg.Done()
		for i := 0; i < 50; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				write(reps[i%2], fmt.Sprintf("acme/probe-%d", i), bytes.Repeat([]byte{'p'}, 10_000+i), &probes)
			}(i)
			time.Sleep(200 * time.Millisecond)
		}
	}()
	var rest []rqtest.Node
	for _, n := range rc.Nodes {
		if n.Name != leader {
			rest = append(rest, n)
		}
	}
	waitFor(t, "a new leader among the other two", 60*time.Second, func() bool { return rc.Leader(rest...) != "" })
	elected := time.Since(killed)
	time.Sleep(rq.CallTimeout + rq.RetryFor + 10*time.Second) // longer than a call can wait: the cluster goes on without the node
	restarted := time.Now()
	if err := rc.StartAgain(leader); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the node that was killed is back in the cluster", 60*time.Second, func() bool {
		for _, n := range rc.Nodes {
			if n.Name == leader {
				st, v := rc.Status(n)
				return (st == "Follower" || st == "Leader") && v == 3
			}
		}
		return false
	})
	time.Sleep(4 * time.Second)
	close(stop)
	wg.Wait()

	codes, probeCodes := map[int]int{}, map[int]int{}
	var firstGood time.Time
	var longest time.Duration
	for _, o := range append(append([]outcome{}, outcomes...), probes...) {
		if !o.at.Before(killed) {
			longest = max(longest, o.at.Sub(o.start))
		}
	}
	for _, o := range outcomes {
		codes[o.code]++
	}
	for _, o := range probes {
		probeCodes[o.code]++
		if o.code == 200 && (firstGood.IsZero() || o.at.Before(firstGood)) {
			firstGood = o.at
		}
	}
	if firstGood.IsZero() {
		t.Fatalf("no write sent after the leader was killed succeeded (answers %v)", probeCodes)
	}
	again := firstGood.Sub(killed)
	t.Logf("writes of the load: %v; writes sent one by one in the 10 s after the kill: %v; a new leader %v after the kill; the first of those succeeded %v after the kill; the longest write "+
		"answered after the kill took %v; the node was started again %v after the kill", codes, probeCodes, elected.Round(100*time.Millisecond), again.Round(100*time.Millisecond),
		longest.Round(100*time.Millisecond), restarted.Sub(killed).Round(time.Second))
	for _, b := range bad {
		t.Error(b)
	}
	if again > rq.RetryFor+5*time.Second {
		t.Errorf("the first write sent after the kill succeeded only %v after it", again.Round(100*time.Millisecond))
	}
	if limit := rq.CallTimeout + rq.RetryFor + 2*time.Second; longest > limit {
		t.Errorf("a write took %v (at most %v)", longest.Round(100*time.Millisecond), limit)
	}

	// afterwards, through both replicas: every acknowledged object whole; one that was refused either absent or whole
	var keys []string
	for k := range sent {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	refusedThere := 0
	for _, p := range reps {
		if c, _ := p.call("GET", "/readyz", "", nil, nil); c != 200 {
			t.Errorf("a replica is not ready at the end: %d", c)
		}
		for _, k := range keys {
			code, d := p.call("GET", "/v1/stores/main/objects/"+k, "", nil, nil)
			switch {
			case acked[k] && (code != 200 || !bytes.Equal(d, sent[k])):
				t.Errorf("acknowledged %s reads %d, %d bytes", k, code, len(d))
			case !acked[k] && code == 200 && !bytes.Equal(d, sent[k]):
				t.Errorf("refused %s reads other bytes (%d)", k, len(d))
			case !acked[k] && code == 200:
				refusedThere++
			case !acked[k] && code != 404:
				t.Errorf("refused %s reads %d", k, code)
			}
		}
	}
	t.Logf("%d objects tried, %d acknowledged; refused but there after all (read through each replica): %d", len(keys), len(acked), refusedThere)
	db := rq.New(url)
	rows, err := db.Query(context.Background(), rq.S("SELECT count(*) FROM storage_objects WHERE store = 'main'"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("rows of objects in the database: %d", rq.Int(rows[0][0]))
	// what the replicas were told by the database (the log is read once the process is stopped)
	seen := map[string]int{}
	for _, p := range reps {
		p.kill9(t)
		for _, line := range strings.Split(p.log.String(), "\n") {
			var rec map[string]any
			if json.Unmarshal([]byte(line), &rec) != nil {
				continue
			}
			for _, v := range rec {
				if s, ok := v.(string); ok && strings.Contains(s, "rqlite: ") {
					seen[s[strings.Index(s, "rqlite: "):]]++
				}
			}
		}
	}
	for m, n := range seen {
		t.Logf("database error x%d: %.160s", n, m)
	}
	if t.Failed() {
		for i, p := range reps {
			for _, line := range strings.Split(p.log.String(), "\n") {
				if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
					t.Logf("replica %d: %.400s", i+1, line)
				}
			}
		}
	}
}
