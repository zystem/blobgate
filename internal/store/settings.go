package store

import (
	"sync/atomic"
	"time"
)

// The times that decide how long a node is waited for and left alone. They are read by goroutines that outlive the call that started them (a node asked again in the background), so they are
// atomic: a plain variable that a test or the start-up code wrote while such a goroutine read it was a data race.
var nodeTimeout, nodeBackoff, reopenAfter atomic.Int64

func init() {
	nodeTimeout.Store(int64(30 * time.Second))
	nodeBackoff.Store(int64(10 * time.Second))
	reopenAfter.Store(int64(10 * time.Second))
}

// NodeTimeout is how long a call to a node may go without a byte moving before it fails (rclone's IO idle timeout; its own default is five minutes). A node that dies with its connections open
// (a power cut, a cable) answers nothing and closes nothing: with rclone's defaults one write waited many minutes and then ten times over. Set at start from BLOBGATE_NODE_TIMEOUT_SECONDS.
func NodeTimeout() time.Duration { return time.Duration(nodeTimeout.Load()) }

// SetNodeTimeout sets NodeTimeout and returns what puts the old value back.
func SetNodeTimeout(d time.Duration) (restore func()) {
	old := nodeTimeout.Swap(int64(d))
	return func() { nodeTimeout.Store(old) }
}

// NodeBackoff is how long a node that failed a write or a read is left alone while others can serve: with a dead node every block of every write paid the whole timeout of the node again (a
// write of 100 MiB with one dead node waited for twenty minutes). The copy for it is queued as before. When the time is over the node is asked on its own, in the background, and callers go
// on without it until it has answered: a caller that was made to try it paid the whole timeout again, every NodeBackoff, for as long as the node was away. Only a write that cannot have
// MinAcks without the node still takes it with it.
func NodeBackoff() time.Duration { return time.Duration(nodeBackoff.Load()) }

// SetNodeBackoff sets NodeBackoff and returns what puts the old value back.
func SetNodeBackoff(d time.Duration) (restore func()) {
	old := nodeBackoff.Swap(int64(d))
	return func() { nodeBackoff.Store(old) }
}

// ReopenAfter is how long a store that could not be opened is left alone before the next try.
func ReopenAfter() time.Duration { return time.Duration(reopenAfter.Load()) }

// SetReopenAfter sets ReopenAfter and returns what puts the old value back.
func SetReopenAfter(d time.Duration) (restore func()) {
	old := reopenAfter.Swap(int64(d))
	return func() { reopenAfter.Store(old) }
}
