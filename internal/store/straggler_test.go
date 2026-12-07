package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
)

// slowPut is a local node whose writes start late: a node that is slow, not away.
type slowPut struct {
	fs.Fs
	delay time.Duration
}

func (s *slowPut) Put(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) (fs.Object, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s.Fs.Put(ctx, in, src, options...)
}

func twoNodes(t *testing.T, slow time.Duration, minAcks int) (*Mirror, *Node) {
	t.Helper()
	open := func() fs.Fs {
		f, err := NodeSpec{Backend: "local", Path: t.TempDir()}.Open(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	fast := NewNode(NodeSpec{Backend: "local"}, open())
	fast.ID = "fast"
	sl := NewNode(NodeSpec{Backend: "local"}, &slowPut{Fs: open(), delay: slow})
	sl.ID = "slow"
	return &Mirror{Name: "s", Nodes: []*Node{sl, fast}, MinAcks: minAcks}, sl
}

// A node that answers after StragglerGrace is left behind when MinAcks are there: the write is answered, the node is named among the failed ones (its copy is queued), and its own write
// goes on and ends well: it is not taken for a node that failed.
func TestSlowNodeIsLeftBehindAndEndsWell(t *testing.T) {
	m, slow := twoNodes(t, StragglerGrace+time.Second, 1)
	body := bytes.Repeat([]byte("x"), 100_000)
	t0 := time.Now()
	res, err := m.Put(context.Background(), "k~g/0", int64(len(body)), bytes.NewReader(body))
	took := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	if took > StragglerGrace+500*time.Millisecond {
		t.Errorf("the write took %v", took)
	}
	if len(res.Failed) != 1 || res.Failed[0] != slow || !errors.Is(res.Errs[0], errBehind) {
		t.Fatalf("failed: %v %v", res.Failed, res.Errs)
	}
	if slow.behind.Load() != 1 || !slow.unwell() {
		t.Fatal("the slow node is not marked as behind")
	}
	deadline := time.Now().Add(5 * time.Second)
	for slow.behind.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if slow.behind.Load() != 0 || slow.failed() {
		t.Fatalf("after its write ended: behind %d, failed %v", slow.behind.Load(), slow.failed())
	}
	if d, err := readWhole(context.Background(), slow, "k~g/0", int64(len(body))); err != nil || !bytes.Equal(d, body) {
		t.Fatalf("the slow node does not have the block: %v", err)
	}
}

// A store that needs every node waits for every node, however slow.
func TestEveryNodeIsWaitedForWhenAllAreNeeded(t *testing.T) {
	m, _ := twoNodes(t, StragglerGrace+time.Second, 2)
	body := []byte("all of them")
	t0 := time.Now()
	res, err := m.Put(context.Background(), "k~g/0", int64(len(body)), bytes.NewReader(body))
	if err != nil || len(res.Failed) != 0 {
		t.Fatalf("%v %v", err, res.Failed)
	}
	if took := time.Since(t0); took < StragglerGrace+time.Second {
		t.Errorf("answered after %v, before the slow node was done", took)
	}
}

// stallAbout is a local node whose answer about its room can be made to hang.
type stallAbout struct {
	fs.Fs
	stalled atomic.Bool
}

func (s *stallAbout) Features() *fs.Features {
	f := *s.Fs.Features()
	about := f.About
	f.About = func(ctx context.Context) (*fs.Usage, error) {
		if s.stalled.Load() {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return about(ctx)
	}
	return &f
}

// A write asks how much room the store has: only the first question waits for the nodes, the next ones get the last answer at once while the nodes are asked again in the background, so a
// node that hangs does not make a write wait for its answer.
func TestFreeDoesNotWaitForANodeThatHangs(t *testing.T) {
	f, err := NodeSpec{Backend: "local", Path: t.TempDir()}.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sa := &stallAbout{Fs: f}
	if sa.Features().About == nil {
		t.Skip("the local backend says nothing about its room here")
	}
	m := &Mirror{Name: "f", Nodes: []*Node{NewNode(NodeSpec{Backend: "local"}, sa)}, MinAcks: 1}
	ctx := context.Background()
	first := m.Free(ctx)
	if !first.Known {
		t.Fatal("the first answer is not known")
	}
	sa.stalled.Store(true)
	m.spaceMu.Lock()
	m.spaceAt = time.Now().Add(-10 * time.Second) // the answer is old: the next question asks the nodes again
	m.spaceMu.Unlock()
	t0 := time.Now()
	if got := m.Free(ctx); got != first {
		t.Errorf("the last answer was not given: %+v", got)
	}
	if took := time.Since(t0); took > 200*time.Millisecond {
		t.Errorf("the question waited %v for the node that hangs", took)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.spaceMu.Lock()
		asking, info := m.spaceAsking, m.spaceInfo
		m.spaceMu.Unlock()
		if !asking {
			if info.Known {
				t.Errorf("a node that did not answer still gives the room: %+v", info)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the question in the background did not end")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
