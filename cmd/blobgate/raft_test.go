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
	k := &killRun{sent: map[string][]byte{}, acked: map[string]bool{}, reps: []*proc{a, b}}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			k.load(w, stop)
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
		k.probe(&wg)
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

	k.report(t, killed, elected, restarted)
	k.verify(t)
	db := rq.New(url)
	rows, err := db.Query(context.Background(), rq.S("SELECT count(*) FROM storage_objects WHERE store = 'main'"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("rows of objects in the database: %d", rq.Int(rows[0][0]))
	k.databaseErrors(t)
}

// killRun is what the writers and the readers of the test of a killed leader share: every key a write was tried for (with its bytes), the ones that were acknowledged, how every write ended, and what
// went wrong. mu guards all of it.
type killRun struct {
	mu       sync.Mutex
	sent     map[string][]byte // every key a write was tried for, with its bytes
	acked    map[string]bool
	outcomes []outcome
	probes   []outcome // the writes sent one by one after the kill, each on its own, not after another write that may be waiting
	bad      []string
	reps     []*proc
}

func (k *killRun) write(p *proc, key string, body []byte, into *[]outcome) int {
	k.mu.Lock()
	k.sent[key] = body
	k.mu.Unlock()
	t0 := time.Now()
	code, d := p.call("PUT", "/v1/stores/main/objects/"+key, "", map[string]string{"X-Content-SHA256": sha(body)}, body)
	k.mu.Lock()
	defer k.mu.Unlock()
	*into = append(*into, outcome{t0, time.Now(), code})
	switch code {
	case 200:
		k.acked[key] = true
	case 503:
	default:
		k.bad = append(k.bad, fmt.Sprintf("PUT %s: %d %.200s", key, code, d))
	}
	return code
}

// load is one writer of the load: it writes through the replicas in turn and reads back the object it wrote before, through the other replica, until stop is closed.
func (k *killRun) load(w int, stop chan struct{}) {
	for i := 0; ; i++ {
		select {
		case <-stop:
			return
		default:
		}
		p := k.reps[(w+i)%2]
		code := k.write(p, fmt.Sprintf("acme/w%d-%d", w, i), bytes.Repeat([]byte{byte('a' + w)}, 20_000+i), &k.outcomes) //nolint:gosec // test: the value is small and known
		if i > 0 && code == 200 {
			k.readBack(fmt.Sprintf("acme/w%d-%d", w, i-1), k.reps[(w+i+1)%2])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// readBack reads an object that was acknowledged, through p: it is whole, or the answer is 503.
func (k *killRun) readBack(key string, p *proc) {
	k.mu.Lock()
	pb, ok := k.sent[key]
	was := k.acked[key]
	k.mu.Unlock()
	if !ok || !was {
		return
	}
	rc, rd := p.call("GET", "/v1/stores/main/objects/"+key, "", nil, nil)
	if rc != 200 && rc != 503 || rc == 200 && !bytes.Equal(rd, pb) {
		k.mu.Lock()
		k.bad = append(k.bad, fmt.Sprintf("GET %s: %d, %d bytes", key, rc, len(rd)))
		k.mu.Unlock()
	}
}

// probe sends a write every 200 ms for 10 s, each on its own.
func (k *killRun) probe(wg *sync.WaitGroup) {
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k.write(k.reps[i%2], fmt.Sprintf("acme/probe-%d", i), bytes.Repeat([]byte{'p'}, 10_000+i), &k.probes)
		}(i)
		time.Sleep(200 * time.Millisecond)
	}
}

// report says how the writes ended and checks the times: the first write sent after the kill succeeded soon, and none took longer than a call can wait.
func (k *killRun) report(t *testing.T, killed time.Time, elected time.Duration, restarted time.Time) {
	codes, probeCodes := map[int]int{}, map[int]int{}
	var firstGood time.Time
	var longest time.Duration
	for _, o := range append(append([]outcome{}, k.outcomes...), k.probes...) {
		if !o.at.Before(killed) {
			longest = max(longest, o.at.Sub(o.start))
		}
	}
	for _, o := range k.outcomes {
		codes[o.code]++
	}
	for _, o := range k.probes {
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
	for _, b := range k.bad {
		t.Error(b)
	}
	if again > rq.RetryFor+5*time.Second {
		t.Errorf("the first write sent after the kill succeeded only %v after it", again.Round(100*time.Millisecond))
	}
	if limit := rq.CallTimeout + rq.RetryFor + 2*time.Second; longest > limit {
		t.Errorf("a write took %v (at most %v)", longest.Round(100*time.Millisecond), limit)
	}
}

// verify reads every key through both replicas: every acknowledged object whole; one that was refused either absent or whole.
func (k *killRun) verify(t *testing.T) {
	var keys []string
	for key := range k.sent {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	refusedThere := 0
	for _, p := range k.reps {
		if c, _ := p.call("GET", "/readyz", "", nil, nil); c != 200 {
			t.Errorf("a replica is not ready at the end: %d", c)
		}
		for _, key := range keys {
			code, d := p.call("GET", "/v1/stores/main/objects/"+key, "", nil, nil)
			switch {
			case k.acked[key] && (code != 200 || !bytes.Equal(d, k.sent[key])):
				t.Errorf("acknowledged %s reads %d, %d bytes", key, code, len(d))
			case !k.acked[key] && code == 200 && !bytes.Equal(d, k.sent[key]):
				t.Errorf("refused %s reads other bytes (%d)", key, len(d))
			case !k.acked[key] && code == 200:
				refusedThere++
			case !k.acked[key] && code != 404:
				t.Errorf("refused %s reads %d", key, code)
			}
		}
	}
	t.Logf("%d objects tried, %d acknowledged; refused but there after all (read through each replica): %d", len(keys), len(k.acked), refusedThere)
}

// databaseErrors logs what the replicas were told by the database (the log is read once the process is stopped), and, when the test failed, their warnings and errors.
func (k *killRun) databaseErrors(t *testing.T) {
	seen := map[string]int{}
	for _, p := range k.reps {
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
		for i, p := range k.reps {
			for _, line := range strings.Split(p.log.String(), "\n") {
				if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
					t.Logf("replica %d: %.400s", i+1, line)
				}
			}
		}
	}
}
