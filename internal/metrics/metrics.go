// Package metrics keeps what the module says about itself for Prometheus: requests, bytes, errors of nodes, the repair queue, the lease, the room in the stores. The labels have few values (the
// route is one of a fixed list, never a key or a store's object), so the number of series does not grow with the data.
package metrics

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/zystem/blobgate/internal/rq"
)

// Registry is the set the module's metrics are in (not the global one: a test makes its own).
var Registry = prometheus.NewRegistry()

var (
	requests = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_requests_total", Help: "Requests answered, by route, method and status."}, []string{"route", "method", "status"})
	duration = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "blobgate_request_duration_seconds", Help: "Time to answer a request, by route.",
		Buckets: []float64{.001, .005, .02, .1, .5, 2, 10, 60}}, []string{"route"})
	bytesTotal = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_bytes_total", Help: "Bytes of bodies received (in) and sent (out)."}, []string{"direction"})
	leftBehind = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_nodes_left_behind_total", Help: "Nodes that a write was answered without while they were still writing (their copy is queued), by store."}, []string{"store"})
	nodeErrors = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_node_errors_total", Help: "Operations that a node of a store failed, by store, node and operation."}, []string{"store", "node", "op"})
	repairs    = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_repair_tasks_total", Help: "Repair tasks worked, by result (done, failed)."}, []string{"result"})
	swept      = prometheus.NewCounter(prometheus.CounterOpts{Name: "blobgate_swept_uploads_total", Help: "Uploads that never ended whose blocks were removed."})
	queueErrs  = prometheus.NewCounter(prometheus.CounterOpts{Name: "blobgate_repair_enqueue_errors_total", Help: "Repair tasks (a copy for a node that missed a write, a removal) that could not be written down in the database."})
	checkMade  = prometheus.NewCounter(prometheus.CounterOpts{Name: "blobgate_check_tasks_total", Help: "Copy tasks made by the check of the inventory."})
	refused    = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_refused_total", Help: "Calls refused, by reason (store_full, busy, auth_limit)."}, []string{"reason"})
	freeBytes  = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "blobgate_store_free_bytes", Help: "Room the store said it had at the last write (only stores that say)."}, []string{"store"})
	totalBytes = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "blobgate_store_total_bytes", Help: "Size the store said it had at the last write."}, []string{"store"})
	dedupObjs  = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_dedup_objects_total", Help: "Objects written whose bytes were in the store already (they took a reference on the blocks that were there), by store."}, []string{"store"})
	dedupBytes = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "blobgate_dedup_saved_bytes_total", Help: "Bytes of those objects: what was not kept a second time, by store."}, []string{"store"})
	setsFreed  = prometheus.NewCounter(prometheus.CounterOpts{Name: "blobgate_sets_removed_total", Help: "Sets of blocks that no object pointed to any more, whose blocks were removed."})
	heldBlocks = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "blobgate_held_blocks", Help: "Places of BLOBGATE_HELD_BLOCKS taken now, by kind (read, write)."}, []string{"kind"})
	heldWait   = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "blobgate_held_wait_seconds", Help: "Time a call that found no free place waited for one, by kind.",
		Buckets: []float64{.01, .1, 1, 5, 15, 30, 120}}, []string{"kind"})
	leaseHeld = prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "blobgate_lease_held", Help: "1 while this replica holds the lease of a job (repair, backup)."}, []string{"name"})
	dbRetries = prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "blobgate_database_retries_total", Help: "Calls to the database sent again: a read that failed, or a write that surely did not run (no connection, or no leader)."},
		func() float64 { return float64(rq.Retries()) })
	lastBackup = prometheus.NewGauge(prometheus.GaugeOpts{Name: "blobgate_last_backup_timestamp_seconds", Help: "When the last backup of the database by this replica was written."})
)

func init() {
	Registry.MustRegister(dbRetries, requests, duration, bytesTotal, nodeErrors, leftBehind, repairs, queueErrs, swept, dedupObjs, dedupBytes, setsFreed, checkMade, refused, freeBytes, totalBytes, heldBlocks, heldWait, leaseHeld, lastBackup,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Request records one answered request.
func Request(route, method string, status int, d time.Duration, in, out int64) {
	requests.WithLabelValues(route, method, statusClass(status)).Inc()
	duration.WithLabelValues(route).Observe(d.Seconds())
	if in > 0 {
		bytesTotal.WithLabelValues("in").Add(float64(in))
	}
	if out > 0 {
		bytesTotal.WithLabelValues("out").Add(float64(out))
	}
}

func statusClass(code int) string {
	if code == 0 {
		return "0" // no answer: the connection was cut
	}
	return strconv.Itoa(code/100) + "xx"
}

// NodeError records an operation that a node failed.
func NodeError(store, node, op string) { nodeErrors.WithLabelValues(store, node, op).Inc() }

// NodesLeftBehind counts the nodes that a write was answered without while they were still writing.
func NodesLeftBehind(store string, n int) { leftBehind.WithLabelValues(store).Add(float64(n)) }

// Repair records a repair task that was done or failed.
func Repair(done bool) {
	repairs.WithLabelValues(map[bool]string{true: "done", false: "failed"}[done]).Inc()
}

// QueueError records a repair task that could not be written down.
func QueueError() { queueErrs.Inc() }

// Swept records uploads that were swept.
func Swept(n int) { swept.Add(float64(n)) }

// CheckMade records copy tasks made by a check.
func CheckMade(n int) { checkMade.Add(float64(n)) }

// Refused records a write that was refused.
func Refused(reason string) { refused.WithLabelValues(reason).Inc() }

// Room records how much room a store said it had.
func Room(store string, free, total int64) {
	freeBytes.WithLabelValues(store).Set(float64(free))
	totalBytes.WithLabelValues(store).Set(float64(total))
}

// Held records a place for a block taken (+1) or given back (-1).
func Held(kind string, n int) { heldBlocks.WithLabelValues(kind).Add(float64(n)) }

// HeldWait records how long a call waited for a place.
func HeldWait(kind string, d time.Duration) { heldWait.WithLabelValues(kind).Observe(d.Seconds()) }

// Lease records whether this replica holds the lease of a job.
func Lease(name string, held bool) {
	v := 0.0
	if held {
		v = 1
	}
	leaseHeld.WithLabelValues(name).Set(v)
}

// BackupWritten records that a backup was written.
func BackupWritten(t time.Time) { lastBackup.Set(float64(t.Unix())) }

// DBCollector reports what only the database knows: the repair queue and the inventory by store. It reads at most every `ttl`, so that a scrape does not load the database.
type DBCollector struct {
	DB  *rq.Client
	TTL time.Duration

	mu     sync.Mutex
	at     time.Time
	repair map[string]float64
	objs   map[string]float64
	staged map[string]float64
	oldest float64
	up     float64
}

var (
	descRepair = prometheus.NewDesc("blobgate_repair_pending", "Repair tasks waiting, by store.", []string{"store"}, nil)
	descOldest = prometheus.NewDesc("blobgate_repair_oldest_age_seconds", "Age of the oldest task waiting in the repair queue.", nil, nil)
	descObjs   = prometheus.NewDesc("blobgate_objects", "Objects the inventory holds, by store.", []string{"store"}, nil)
	descStaged = prometheus.NewDesc("blobgate_staged_bytes", "Bytes of the parts of uploads that have not ended, by store: room that is taken and belongs to no object yet.", []string{"store"}, nil)
	descUp     = prometheus.NewDesc("blobgate_database_up", "1 when the database answered the last time it was asked.", nil, nil)
)

// Describe implements prometheus.Collector.
func (c *DBCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- descRepair
	ch <- descOldest
	ch <- descObjs
	ch <- descUp
	ch <- descStaged
}

// Collect implements prometheus.Collector.
func (c *DBCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) >= c.TTL {
		c.at = time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		c.up, c.repair, c.objs, c.staged, c.oldest = 0, map[string]float64{}, map[string]float64{}, map[string]float64{}, 0
		if rows, err := c.DB.QueryWeak(ctx, rq.S("SELECT store, count(*), min(since) FROM storage_repair GROUP BY store")); err == nil {
			c.up = 1
			for _, r := range rows {
				c.repair[rq.Str(r[0])] = float64(rq.Int(r[1]))
				if age := float64(time.Now().Unix() - rq.Int(r[2])); age > c.oldest {
					c.oldest = age
				}
			}
		}
		if rows, err := c.DB.QueryWeak(ctx, rq.S("SELECT store, count(*) FROM storage_objects GROUP BY store")); err == nil {
			for _, r := range rows {
				c.objs[rq.Str(r[0])] = float64(rq.Int(r[1]))
			}
		}
		if rows, err := c.DB.QueryWeak(ctx, rq.S("SELECT store, sum(CASE WHEN stored_size > 0 THEN stored_size ELSE size END) FROM storage_parts GROUP BY store")); err == nil {
			for _, r := range rows {
				c.staged[rq.Str(r[0])] = float64(rq.Int(r[1]))
			}
		}
	}
	for s, v := range c.repair {
		ch <- prometheus.MustNewConstMetric(descRepair, prometheus.GaugeValue, v, s)
	}
	for s, v := range c.objs {
		ch <- prometheus.MustNewConstMetric(descObjs, prometheus.GaugeValue, v, s)
	}
	for s, v := range c.staged {
		ch <- prometheus.MustNewConstMetric(descStaged, prometheus.GaugeValue, v, s)
	}
	ch <- prometheus.MustNewConstMetric(descOldest, prometheus.GaugeValue, c.oldest)
	ch <- prometheus.MustNewConstMetric(descUp, prometheus.GaugeValue, c.up)
}

// Handler serves the metrics in the text format.
func Handler() http.Handler { return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{}) }

// Route names a request for the metrics: one of a fixed list, never a key. `shim` marks the port for shims.
func Route(method, path string, query map[string][]string, shim bool) string {
	has := func(k string) bool { _, ok := query[k]; return ok }
	switch {
	case path == "/healthz" || path == "/readyz":
		return "health"
	case path == "/metrics":
		return "metrics"
	case path == "/status" || path == "/status.json" || path == "/status.js" || path == "/status.css":
		return "status"
	case path == "/v1/openapi.yaml":
		return "openapi"
	case path == "/v1/stores":
		return "stores"
	case strings.HasPrefix(path, "/v1/admin/"):
		return "admin"
	case shim && strings.HasPrefix(path, "/s/"):
		if method == http.MethodPut {
			return "shim_part_put"
		}
		return "shim_read"
	case strings.HasPrefix(path, "/v1/stores/"):
		switch method {
		case http.MethodPut:
			if has("upload") {
				return "part_put"
			}
			return "object_put"
		case http.MethodPost:
			if has("uploads") {
				return "upload_begin"
			}
			return "upload_complete"
		case http.MethodGet:
			if has("stat") {
				return "stat"
			}
			if has("parts") {
				return "parts"
			}
			return "read"
		case http.MethodDelete:
			if has("upload") {
				return "upload_abort"
			}
			return "object_delete"
		}
	}
	return "other"
}

// RegisterDB adds the collector of what the database knows.
func RegisterDB(db *rq.Client, ttl time.Duration) {
	Registry.MustRegister(&DBCollector{DB: db, TTL: ttl})
}

// Deduplicated records an object whose bytes were in the store already.
func Deduplicated(store string, size int64) {
	dedupObjs.WithLabelValues(store).Inc()
	dedupBytes.WithLabelValues(store).Add(float64(size))
}

// SetsRemoved records sets of blocks that were removed because no object pointed to them.
func SetsRemoved(n int) { setsFreed.Add(float64(n)) }

// S3Route names a call of the S3 door for the metrics: one of a fixed list, never a bucket or a key.
func S3Route(method, path string, query map[string][]string) string {
	has := func(k string) bool { _, ok := query[k]; return ok }
	if path == "/healthz" {
		return "health"
	}
	p := strings.TrimPrefix(path, "/")
	_, key, _ := strings.Cut(p, "/")
	switch {
	case p == "":
		return "s3_buckets"
	case key == "":
		if method == http.MethodPost {
			return "s3_delete_many"
		}
		return "s3_bucket"
	}
	switch method {
	case http.MethodPut:
		if has("uploadId") {
			return "s3_part_put"
		}
		return "s3_put"
	case http.MethodPost:
		if has("uploads") {
			return "s3_upload_begin"
		}
		return "s3_upload_complete"
	case http.MethodGet:
		if has("uploadId") {
			return "s3_parts"
		}
		return "s3_get"
	case http.MethodHead:
		return "s3_head"
	case http.MethodDelete:
		if has("uploadId") {
			return "s3_upload_abort"
		}
		return "s3_delete"
	}
	return "other"
}
