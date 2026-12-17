package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/object"

	"github.com/zystem/blobgate/internal/metrics"
	"github.com/zystem/blobgate/internal/space"
)

// Node is an opened node of a store.
type Node struct {
	ID   string
	Spec NodeSpec
	F    fs.Fs

	downUntil atomic.Int64  // 0: the node is well. Else a write or a read of it failed, and no caller waits for it until it has answered again; unix nanoseconds of when it is next asked (see NodeBackoff)
	behind    atomic.Int32  // writes that were answered without this node and that it is still doing
	trying    atomic.Bool   // a call of the node on its own is going on, to see whether it answers again
	slots     chan struct{} // how many writes a node takes at once (a server limits the connections and the handshakes it takes from one client; 24 writers made an SFTP server refuse some)
	made      sync.Map      // directories that this process has made on the node
	mkMu      sync.Mutex    // directories are made one at a time on a node: two writers that make the same parent at the same moment make some servers answer "file exists" (SFTP) and fail
}

func (n *Node) failed() bool { return n.downUntil.Load() != 0 }
func (n *Node) due() bool    { return n.failed() && time.Now().UnixNano() >= n.downUntil.Load() }
func (n *Node) markDown()    { n.downUntil.Store(time.Now().Add(NodeBackoff()).UnixNano()) }
func (n *Node) markUp()      { n.downUntil.Store(0) }

// unwell: the node failed and has not answered since, or it is still doing a write that was answered without it. Calls leave it out, or ask it last, while the others are enough.
func (n *Node) unwell() bool { return n.failed() || n.behind.Load() > 0 }

// ProbeFailed is what the probe of the status page says of a node that did not answer it ProbeDownAfter times in a row: the writes and reads leave it out, as if one of them had failed, until
// it answers again. Without it a node that lost its network was found by the first call that met it, which waited for the node's whole timeout.
func (n *Node) ProbeFailed() { n.markDown() }

// ProbeAnswered is what the probe says of a node that answered it: it is tried again by the next calls.
func (n *Node) ProbeAnswered() {
	if n.failed() {
		n.markUp()
	}
}

// ProbeDownAfter is how many probes in a row a node may miss before it is left out of the calls: one slow answer is not a node that is away.
const ProbeDownAfter = 2

// askAgain lists the root of a failed node whose time is over, on its own: an answer makes the node well, a failure leaves it alone for another NodeBackoff. One call at a time.
func (n *Node) askAgain() {
	if !n.due() || !n.trying.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer n.trying.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), NodeTimeout())
		defer cancel()
		if _, err := n.F.List(ctx, ""); err != nil && !errors.Is(err, fs.ErrorDirNotFound) {
			n.markDown()
			return
		}
		n.markUp()
	}()
}

// leftOut says for every node whether a call that does not need all of them is to leave it out: it failed and has not answered since, or it is still doing a write that was answered
// without it. When every node did, none is left out (there is nothing
// else to try). A node whose time is over is asked again in the background.
func (m *Mirror) leftOut() []bool {
	skip := make([]bool, len(m.Nodes))
	out := 0
	for i, node := range m.Nodes {
		if node.unwell() {
			if node.failed() {
				node.askAgain()
			}
			skip[i] = true
			out++
		}
	}
	if out == len(m.Nodes) {
		return make([]bool, len(m.Nodes))
	}
	return skip
}

var errSkipped = errors.New("the node failed a moment ago and is not tried again yet")

// NewNode makes a node of an opened Fs; it takes NodeWrites writes at the same time.
func NewNode(spec NodeSpec, f fs.Fs) *Node {
	return &Node{ID: spec.ID(), Spec: spec, F: f, slots: make(chan struct{}, NodeWrites)}
}

// makeDir makes the directory that holds the directory of the blocks (`<escaped key path>` of `<path>~<generation>/<n>`), under the node's lock, and remembers that it is there: the directory
// of the generation is new for every write, and rclone makes it with the file, but a directory that many writers share is made by one at a time. A failure is not reported: the write says what
// really cannot be done.
func (n *Node) makeDir(ctx context.Context, rel string) {
	dir := path.Dir(path.Dir(rel))
	if dir == "." || dir == "/" {
		return
	}
	if _, ok := n.made.Load(dir); ok {
		return
	}
	n.mkMu.Lock()
	defer n.mkMu.Unlock()
	if _, ok := n.made.Load(dir); ok {
		return
	}
	if err := n.F.Mkdir(ctx, dir); err == nil {
		n.made.Store(dir, true)
	}
}

// Mirror writes to all its nodes, confirms by MinAcks, and reads from the first node that has a block that checks out.
type Mirror struct {
	Name    string
	Nodes   []*Node
	MinAcks int // already resolved: 1..len(Nodes)
	// SoftDelete is how long a deleted object is kept in the trash; 0: removed at once
	SoftDelete time.Duration
	// Dedup is "", "tenant" or "store": the scope inside which objects with the same bytes share their blocks
	Dedup string
	// Enc, if set, seals the blocks of this store (Enc.Current != 0) and opens the sealed ones that it has the key for
	Enc *Cipher
	// SpaceURL, if set, is where an S3 store says how much room it has (Garage's /metrics)
	SpaceURL string

	spaceMu     sync.Mutex
	spaceAt     time.Time
	spaceInfo   space.Info
	spaceAsking bool // the nodes are being asked in the background
}

// ErrNotFound is returned by a read of a block that no node has in a form that checks out and no node failed on: the block is not there.
var ErrNotFound = errors.New("no such block")

// ErrUnavailable is returned when nodes failed (not answered, or refused) and none could give the block.
type ErrUnavailable struct{ Detail string }

func (e *ErrUnavailable) Error() string { return e.Detail }

// WriteResult says which nodes took a block.
type WriteResult struct {
	SHA256 string
	Bytes  int64
	Failed []*Node // nodes that did not take it (the repair queue gets them)
	Errs   []error // why, in the same order
}

// fanout hands the bytes of a write to every node. Each node has a lane: a short queue of chunks and a goroutine that writes them to the pipe the node reads from, so that a node that stops
// taking bytes (it died in the middle of a block; its connection is open and silent) holds up only its own lane and not the nodes that are well: they would otherwise wait with no byte
// moving for as long as the dead one is given, and be cut by their own idle timeout at the same time.
type fanout struct {
	pipes  []*io.PipeWriter
	lanes  []chan []byte
	dead   []atomic.Bool // the node failed, or was left behind: no more bytes are given to it
	errs   []error
	srcErr error // set before the lanes are closed
}

// laneChunks is how many chunks (256 KiB each) a node may be behind the others; a node that has not taken one for half of NodeTimeout is left behind (it fails the write; the repair queue gets it).
const laneChunks = 8

// Put reads size bytes from src and writes them to every node under rel, at the same time, without holding the block: the slowest node sets the pace. It returns when every node
// is done. The error is non-nil when fewer than MinAcks nodes took the block (the bytes that did arrive are left for the caller to delete) or src failed.
func (m *Mirror) Put(ctx context.Context, rel string, size int64, src io.Reader) (WriteResult, error) {
	return m.put(ctx, rel, size, src, true)
}

func (m *Mirror) put(ctx context.Context, rel string, size int64, src io.Reader, breaker bool) (WriteResult, error) {
	n := len(m.Nodes)
	skip := m.chooseSkip(breaker)
	// a write that has MinAcks nodes may leave the others behind (see StragglerGrace); a write that needs every node waits for every node
	mayLeave := breaker && m.MinAcks < n-countTrue(skip)
	// a place on every node, taken in the order of the nodes: two writers that wait for each other's nodes would never end if they took them in another order; from here every node gives its
	// place back when its write is done
	if err := m.takeSlots(ctx, skip); err != nil {
		return WriteResult{}, err
	}
	// the nodes write with a context of their own: the caller's ends the writes while the call goes on, not the ones of nodes left behind after it has been answered
	wctx, cancelW := context.WithCancel(context.WithoutCancel(ctx))
	answered := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			cancelW()
		case <-answered:
		}
	}()
	fo := &fanout{pipes: make([]*io.PipeWriter, n), lanes: make([]chan []byte, n), dead: make([]atomic.Bool, n), errs: make([]error, n)}
	done := make(chan int, n) // a node that is done: its write returned and its lane is empty
	active := 0
	for i, node := range m.Nodes {
		pr, pw := io.Pipe()
		fo.pipes[i] = pw
		fo.lanes[i] = make(chan []byte, laneChunks)
		if skip[i] {
			fo.dead[i].Store(true)
			fo.errs[i] = errSkipped
			continue
		}
		active++
		laneDone := make(chan struct{})
		go fo.runLane(i, laneDone)
		go func(i int, node *Node, pr *io.PipeReader) {
			node.makeDir(wctx, rel)
			_, err := node.F.Put(wctx, pr, object.NewStaticObjectInfo(rel, time.Now(), size, true, nil, nil))
			if err != nil {
				fo.errs[i] = err
			}
			_ = pr.CloseWithError(errors.New("node is done"))
			<-laneDone
			<-node.slots
			done <- i
		}(i, node, pr)
	}
	start := time.Now()
	// a node that takes nothing for this long while the bytes are there is left behind (it fails the write; the repair queue gets it); with nodes to spare that is StragglerGrace, else half
	// of the idle timeout, so that the nodes that are well are not held longer than their own timeout
	laneWait := NodeTimeout() / 2
	if mayLeave {
		laneWait = min(laneWait, StragglerGrace)
	}
	digest, total, srcErr := fo.feed(src, laneWait)
	if srcErr == nil && total != size {
		srcErr = fmt.Errorf("the body is %d bytes, not the %d announced", total, size)
	}
	fo.srcErr = srcErr // read by the lanes after their channel is closed
	for _, ch := range fo.lanes {
		close(ch)
	}
	finished, _ := m.awaitNodes(fo, done, active, mayLeave && srcErr == nil, start)
	close(answered)
	res, behind, ok := m.collect(fo, skip, finished, srcErr)
	if len(behind) == 0 {
		cancelW()
	} else {
		metrics.NodesLeftBehind(m.Name, len(behind))
		go m.settleBehind(fo, done, behind, cancelW)
	}
	res.SHA256, res.Bytes = hex.EncodeToString(digest), total
	if srcErr != nil {
		return res, srcErr
	}
	if ok < m.MinAcks {
		return res, m.notEnough(res, ok)
	}
	return res, nil
}

// chooseSkip says which nodes a write leaves out: the nodes that failed are skipped until they have answered again, unless every node did fail (then there is nothing else to try).
func (m *Mirror) chooseSkip(breaker bool) []bool {
	n := len(m.Nodes)
	skip := make([]bool, n)
	if !breaker {
		return skip
	}
	// a node that failed, or that is still doing a write that was answered without it, is not waited for while the others are enough
	well := 0
	for _, node := range m.Nodes {
		if !node.unwell() {
			well++
		}
	}
	for i, node := range m.Nodes {
		switch {
		case !node.unwell():
		case well < m.MinAcks && (!node.failed() || node.due()): // the write cannot be done without it: it is the one that asks
		default:
			skip[i] = true
			if node.failed() {
				node.askAgain()
			}
		}
	}
	all := true
	for _, s := range skip {
		all = all && s
	}
	if all {
		skip = make([]bool, n)
	}
	return skip
}

// takeSlots takes a place on every node that is not skipped, in the order of the nodes. When ctx ends it gives back the places it took and returns the error of ctx.
func (m *Mirror) takeSlots(ctx context.Context, skip []bool) error {
	var held []*Node
	for i, node := range m.Nodes {
		if skip[i] {
			continue
		}
		select {
		case node.slots <- struct{}{}:
			held = append(held, node)
		case <-ctx.Done():
			for _, h := range held {
				<-h.slots
			}
			return ctx.Err()
		}
	}
	return nil
}

// runLane writes the chunks of the lane of node i to the pipe the node reads from, and closes the pipe when the lane is closed (with the error of the source, if it had one).
func (fo *fanout) runLane(i int, laneDone chan struct{}) {
	defer close(laneDone)
	for chunk := range fo.lanes[i] {
		if fo.dead[i].Load() {
			continue // what is left in the queue of a node that failed is dropped
		}
		if _, werr := fo.pipes[i].Write(chunk); werr != nil {
			fo.dead[i].Store(true)
		}
	}
	if fo.srcErr != nil {
		_ = fo.pipes[i].CloseWithError(fo.srcErr)
	} else {
		_ = fo.pipes[i].Close()
	}
}

// feed reads src and gives every chunk to the lane of every node that is not dead; a node whose lane takes nothing for laneWait is dead from then on. It returns the SHA-256 of what it read, how
// many bytes that was, and the error of src (io.EOF is the end, not an error).
func (fo *fanout) feed(src io.Reader, laneWait time.Duration) ([]byte, int64, error) {
	h := sha256.New()
	var total int64
	buf := make([]byte, 256<<10)
	for {
		k, err := src.Read(buf)
		if k > 0 {
			h.Write(buf[:k])
			total += int64(k)
			for i := range fo.lanes {
				if fo.dead[i].Load() {
					continue
				}
				chunk := make([]byte, k)
				copy(chunk, buf[:k])
				timer := time.NewTimer(laneWait)
				select {
				case fo.lanes[i] <- chunk:
					timer.Stop()
				case <-timer.C:
					fo.dead[i].Store(true)
					_ = fo.pipes[i].CloseWithError(errors.New("the node stopped taking bytes"))
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return h.Sum(nil), total, err
		}
	}
}

// awaitNodes waits for the nodes: all of them, or, once MinAcks have taken the block and mayLeave is true, as long again as the write has taken so far (at least StragglerGrace). It returns which
// nodes finished and how many of those took the block.
func (m *Mirror) awaitNodes(fo *fanout, done chan int, active int, mayLeave bool, start time.Time) ([]bool, int) {
	finished := make([]bool, len(m.Nodes))
	ok, pending := 0, active
	var grace <-chan time.Time
	for pending > 0 {
		select {
		case i := <-done:
			finished[i] = true
			pending--
			if fo.errs[i] == nil && !fo.dead[i].Load() {
				ok++
			}
			if mayLeave && ok >= m.MinAcks && pending > 0 && grace == nil {
				grace = time.After(max(StragglerGrace, time.Since(start)))
			}
		case <-grace:
			return finished, ok
		}
	}
	return finished, ok
}

// collect says what became of every node: the ones that took the block are marked up, the ones that did not are in res.Failed with their errors, the ones still writing are behind (the caller queues
// the copy for them, as for a node that failed; if their write ends well after all, the repair finds the block there). ok is how many took the block.
func (m *Mirror) collect(fo *fanout, skip, finished []bool, srcErr error) (res WriteResult, behind []*Node, ok int) {
	for i, node := range m.Nodes {
		if !skip[i] && !finished[i] {
			behind = append(behind, node)
			node.behind.Add(1)
			res.Failed = append(res.Failed, node)
			res.Errs = append(res.Errs, errBehind)
			continue
		}
		if fo.errs[i] == nil && !fo.dead[i].Load() {
			ok++
			node.markUp()
			continue
		}
		e := fo.errs[i]
		if e == nil {
			e = errors.New("the node stopped reading")
		}
		res.Failed = append(res.Failed, node)
		res.Errs = append(res.Errs, e)
		if !skip[i] && srcErr == nil && !IsNoSpace(e) {
			node.markDown()
		}
		metrics.NodeError(m.Name, node.ID, "write")
	}
	return res, behind, ok
}

// settleBehind waits for the writes that were left behind: they end in their own time (the node's timeout at most), and what they end with is what the node is taken for.
func (m *Mirror) settleBehind(fo *fanout, done chan int, behind []*Node, cancelW context.CancelFunc) {
	for range behind {
		i := <-done
		node := m.Nodes[i]
		if fo.errs[i] == nil && !fo.dead[i].Load() {
			node.markUp()
		} else {
			if e := fo.errs[i]; e == nil || !IsNoSpace(e) {
				node.markDown()
			}
			metrics.NodeError(m.Name, node.ID, "write")
		}
		node.behind.Add(-1)
	}
	cancelW()
}

// notEnough is the error of a write that fewer than MinAcks nodes took: no space when nodes said so, else unavailable.
func (m *Mirror) notEnough(res WriteResult, ok int) error {
	var full []string
	detail := ""
	for i, f := range res.Failed {
		if IsNoSpace(res.Errs[i]) {
			full = append(full, f.Label())
			detail = res.Errs[i].Error()
		}
	}
	if len(full) > 0 {
		return &ErrNoSpace{Store: m.Name, Nodes: full, Detail: detail}
	}
	return &ErrUnavailable{fmt.Sprintf("%d of %d nodes took the block, %d are needed: %v", ok, len(m.Nodes), m.MinAcks, res.Errs)}
}

func countTrue(b []bool) int {
	c := 0
	for _, x := range b {
		if x {
			c++
		}
	}
	return c
}

// StragglerGrace is the least time a write waits, once MinAcks nodes have taken the block, for the nodes that have not answered yet; it waits as long again as the write took until then if
// that is longer. A node still writing after it is left behind: the write is answered, the copy for the node is queued, and the node's own write goes on in the background until it ends or its
// timeout ends it (a failure then makes the node one that failed). Until it has ended, the next writes leave that node out if they can have MinAcks without it. A node that takes no bytes
// for this long while the others take them is left behind too. A store that needs every node (min_acks 0) waits for every node, as before. Without it the first write after a node lost its
// network waited for the node's whole idle timeout (33 s with the default of 30, 2026-11-29).
var StragglerGrace = 2 * time.Second

var errBehind = errors.New("the node had not answered when the write was answered; its copy is queued")

// ReadBlock reads one whole block from the first node that has it and whose bytes have the wanted SHA-256: a block that fails the check counts as missing on that node. Memory is the block.
func (m *Mirror) ReadBlock(ctx context.Context, rel, wantSHA string, size int64) ([]byte, error) {
	data, _, err := m.ReadBlockBad(ctx, rel, wantSHA, size)
	return data, err
}

// ReadBlockBad is ReadBlock that also says which nodes were met with a copy that is there and is not the block (the wrong bytes, or a wrong length), and, when another node gave the block, which nodes
// did not have it at all (a disk that was lost): the caller queues a repair for them, so that damage or a loss that a read walked round does not wait for a check (the deep one is off by default) while the
// other copy is the only good one.
func (m *Mirror) ReadBlockBad(ctx context.Context, rel, wantSHA string, size int64) ([]byte, []*Node, error) {
	var bad, lost []*Node
	var failures []string
	missing := 0
	// the nodes that failed and have not answered since come last: a dead node first in the list cost its whole timeout for every block
	order := make([]*Node, 0, len(m.Nodes))
	for _, node := range m.Nodes {
		if !node.unwell() {
			order = append(order, node)
		}
	}
	for _, node := range m.Nodes {
		if node.unwell() {
			if node.failed() {
				node.askAgain()
			}
			order = append(order, node)
		}
	}
	for _, node := range order {
		data, err := readWhole(ctx, node, rel, size)
		switch {
		case err == nil && sum(data) == wantSHA:
			node.markUp()
			return data, append(bad, lost...), nil
		case err == nil:
			failures = append(failures, node.ID+": the block does not match its digest")
			bad = append(bad, node)
			metrics.NodeError(m.Name, node.ID, "damaged")
		case isWrongBlock(err):
			failures = append(failures, node.ID+": "+err.Error())
			bad = append(bad, node)
			metrics.NodeError(m.Name, node.ID, "damaged")
		case errors.Is(err, fs.ErrorObjectNotFound) || errors.Is(err, fs.ErrorDirNotFound):
			missing++
			lost = append(lost, node)
		default:
			failures = append(failures, node.ID+": "+err.Error())
			node.markDown()
			metrics.NodeError(m.Name, node.ID, "read")
		}
	}
	if len(failures) == 0 && missing == len(m.Nodes) {
		return nil, nil, ErrNotFound
	}
	return nil, bad, &ErrUnavailable{fmt.Sprintf("no node could give %s: %v", rel, failures)}
}

// errWrongLength is what readWhole says of a block that is shorter or longer than it must be: the node answered, the copy is damaged (not a node that is down).
type errWrongLength struct{ msg string }

func (e *errWrongLength) Error() string { return e.msg }

func isWrongBlock(err error) bool { var w *errWrongLength; return errors.As(err, &w) }

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func readWhole(ctx context.Context, n *Node, rel string, size int64) ([]byte, error) {
	o, err := n.F.NewObject(ctx, rel)
	if err != nil {
		return nil, err
	}
	rc, err := o.Open(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	// the buffer is made of the size the block must have: reading with a growing buffer holds up to twice the block while it grows
	data := make([]byte, size)
	if _, err := io.ReadFull(rc, data); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, &errWrongLength{fmt.Sprintf("the block is shorter than the %d bytes it must have", size)}
		}
		return nil, err
	}
	var extra [1]byte
	if k, _ := rc.Read(extra[:]); k > 0 {
		return nil, &errWrongLength{fmt.Sprintf("the block is longer than the %d bytes it must have", size)}
	}
	return data, nil
}

// DeleteDir removes a directory of blocks from every node (one that is not there is fine) and returns the nodes where it failed. A node that failed before and has not answered since is not
// waited for: it is returned with the failed ones, and the caller's repair task removes the directory later.
func (m *Mirror) DeleteDir(ctx context.Context, dir string) []*Node {
	var failed []*Node
	var mu sync.Mutex
	var wg sync.WaitGroup
	skip := m.leftOut()
	for i, node := range m.Nodes {
		if skip[i] {
			mu.Lock()
			failed = append(failed, node)
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func(node *Node) {
			defer wg.Done()
			if err := removeDir(ctx, node, dir); err != nil {
				mu.Lock()
				failed = append(failed, node)
				mu.Unlock()
			}
		}(node)
	}
	wg.Wait()
	return failed
}

func removeDir(ctx context.Context, n *Node, dir string) error {
	entries, err := n.F.List(ctx, dir)
	if errors.Is(err, fs.ErrorDirNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if o, ok := e.(fs.Object); ok {
			if err := o.Remove(ctx); err != nil && !errors.Is(err, fs.ErrorObjectNotFound) {
				return err
			}
		}
	}
	if err := n.F.Rmdir(ctx, dir); err != nil && !errors.Is(err, fs.ErrorDirNotFound) {
		return err
	}
	return nil
}

// Free is how much room the store has: the least of what its nodes say; Known is false when no node says. Only the first question waits for the nodes; after that the answer is what they
// said last, and when it is older than 5 seconds the nodes are asked again in the background: every write asks, and a node that had gone silent made the first write after it wait 3 seconds
// more for this answer (2026-12-07).
func (m *Mirror) Free(ctx context.Context) space.Info {
	m.spaceMu.Lock()
	defer m.spaceMu.Unlock()
	if m.spaceAt.IsZero() {
		m.spaceAt, m.spaceInfo = time.Now(), m.askSpace(ctx)
		return m.spaceInfo
	}
	if time.Since(m.spaceAt) >= 5*time.Second && !m.spaceAsking {
		m.spaceAsking = true
		bg := context.WithoutCancel(ctx) // the question outlives the write that started it; askSpace gives every node 3 seconds at most
		go func() {
			info := m.askSpace(bg)
			m.spaceMu.Lock()
			m.spaceAt, m.spaceInfo, m.spaceAsking = time.Now(), info, false
			m.spaceMu.Unlock()
		}()
	}
	return m.spaceInfo
}

// askSpace asks the nodes how much room they have, all at once, each for 3 seconds at most.
func (m *Mirror) askSpace(ctx context.Context) space.Info {
	if m.SpaceURL != "" {
		if i, ok := garageSpace(ctx, m.SpaceURL); ok {
			return i
		}
		return space.Info{}
	}
	skip := m.leftOut() // a node that does not answer is not asked
	answers := make([]*fs.Usage, len(m.Nodes))
	var wg sync.WaitGroup
	for i, n := range m.Nodes {
		ab := n.F.Features().About
		if ab == nil || skip[i] {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if u, err := ab(cctx); err == nil {
				answers[i] = u
			}
		}(i)
	}
	wg.Wait()
	info := space.Info{}
	for _, u := range answers {
		if u == nil || u.Free == nil || u.Total == nil {
			continue
		}
		if !info.Known || *u.Free < info.Free {
			info = space.Info{Known: true, Free: *u.Free, Total: *u.Total}
		}
	}
	return info
}

// Check is the admin call `:check`: whether the bucket of an S3 node has versioning on (refused: no room would ever be freed), then the round trip: write a block, read it back, delete it, make
// and remove a directory. It returns "" or what failed, and what only warns.
func (m *Mirror) Check(ctx context.Context) (bad string, warnings []string) {
	if bad, warnings = m.versioningCheck(ctx); bad != "" {
		return bad, warnings
	}
	return m.roundTrip(ctx), warnings
}

func (m *Mirror) roundTrip(ctx context.Context) string {
	body := []byte("blobgate store check")
	rel := "_check/probe~check/0"
	res, err := m.put(ctx, rel, int64(len(body)), bytesReader(body), false)
	if err != nil {
		return "put: " + err.Error()
	}
	if len(res.Failed) > 0 {
		return fmt.Sprintf("put: node %s: %v", res.Failed[0].ID, res.Errs[0])
	}
	for _, n := range m.Nodes {
		data, err := readWhole(ctx, n, rel, int64(len(body)))
		if err != nil || string(data) != string(body) {
			return fmt.Sprintf("get: node %s: %v", n.ID, err)
		}
	}
	if failed := m.DeleteDir(ctx, "_check/probe~check"); len(failed) > 0 {
		return "delete: node " + failed[0].ID
	}
	for _, n := range m.Nodes {
		if _, err := n.F.NewObject(ctx, rel); err == nil {
			return "delete: the block is still on node " + n.ID
		}
	}
	return ""
}

// Sealing says whether new blocks of this store are sealed.
func (m *Mirror) Sealing() bool { return m.Enc != nil && m.Enc.Current != 0 }

// NodeByID finds a node of the store.
func (m *Mirror) NodeByID(id string) *Node {
	for _, n := range m.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// Verify says whether the node holds the block as it should be: with deep, the bytes are read and their SHA-256 compared; without, only the size (all that a node is asked for in the
// ordinary check). nil when it does; an error that wraps fs.ErrorObjectNotFound when the block is not there.
func (n *Node) Verify(ctx context.Context, rel string, size int64, sha string, deep bool) error {
	if deep {
		data, err := readWhole(ctx, n, rel, size)
		if err != nil {
			return err
		}
		if sum(data) != sha {
			return errors.New("the block does not match its digest")
		}
		return nil
	}
	o, err := n.F.NewObject(ctx, rel)
	if err != nil {
		return err
	}
	if o.Size() != size {
		return fmt.Errorf("the block is %d bytes, not %d", o.Size(), size)
	}
	return nil
}

// RemoveDir removes a directory of blocks from this node (one that is not there is fine).
func (n *Node) RemoveDir(ctx context.Context, dir string) error { return removeDir(ctx, n, dir) }

// KeepOnly removes from every node the files of a directory whose names are not in `keep`. It is for what is garbage already: a node that fails keeps it until the directory goes.
func (m *Mirror) KeepOnly(ctx context.Context, dir string, keep map[string]bool) {
	var wg sync.WaitGroup
	skip := m.leftOut()
	for i, node := range m.Nodes {
		if skip[i] {
			continue
		}
		wg.Add(1)
		go func(node *Node) {
			defer wg.Done()
			entries, err := node.F.List(ctx, dir)
			if err != nil {
				return
			}
			for _, e := range entries {
				if o, ok := e.(fs.Object); ok && !keep[path.Base(o.Remote())] {
					_ = o.Remove(ctx)
				}
			}
		}(node)
	}
	wg.Wait()
}

// RemoveBlock removes one block from this node (one that is not there is fine).
func (n *Node) RemoveBlock(ctx context.Context, rel string) error {
	o, err := n.F.NewObject(ctx, rel)
	if errors.Is(err, fs.ErrorObjectNotFound) || errors.Is(err, fs.ErrorDirNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := o.Remove(ctx); err != nil && !errors.Is(err, fs.ErrorObjectNotFound) {
		return err
	}
	return nil
}

// CopyTo gives a node the block, read from another node whose copy has the wanted SHA-256 (a node never checks anything: the digest is the one in the database). The block is held in
// memory while it is copied; repair does one at a time.
func (m *Mirror) CopyTo(ctx context.Context, dst *Node, rel, sha string, size int64) error {
	var data []byte
	var last error
	for _, n := range m.Nodes {
		if n == dst {
			continue
		}
		d, err := readWhole(ctx, n, rel, size)
		if err == nil && sum(d) == sha {
			data = d
			break
		}
		last = err
		if err == nil {
			last = errors.New("the block does not match its digest")
		}
	}
	if data == nil {
		return fmt.Errorf("no other node has a good copy of the block (%v)", last)
	}
	one := &Mirror{Name: m.Name, Nodes: []*Node{dst}, MinAcks: 1}
	res, err := one.Put(ctx, rel, size, bytesReader(data))
	if err != nil {
		return err
	}
	if res.SHA256 != sha {
		return errors.New("the copy does not match its digest")
	}
	return nil
}
