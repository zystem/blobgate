// Package db holds the tables of the module (docs/storage-module.md): all `storage_*`, so that the module never touches a table of the core and the core never touches these.
package db

import (
	"context"
	"fmt"

	"github.com/zystem/blobgate/internal/rq"
)

var ddl = []string{
	// the named stores; the secrets (a JSON of the options of each node that rclone wants obscured) are sealed with the module's key, the name of the store as additional data
	`CREATE TABLE IF NOT EXISTS storage_stores (
       name TEXT PRIMARY KEY, kind TEXT NOT NULL, config TEXT NOT NULL, secret TEXT NOT NULL,
       is_default INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)`,
	// every object the module fixed: one row, the generation and the SHA-256 of every block (a JSON list). The row is the commit: blocks of another generation are not part of the object.
	`CREATE TABLE IF NOT EXISTS storage_objects (
       store TEXT NOT NULL, key TEXT NOT NULL, size INTEGER NOT NULL, written_at INTEGER NOT NULL, PRIMARY KEY (store, key))`,
	// what a node of a mirror has to be given (`copy`) or to lose (`delete`, `purge`) for a path; the last operation on a path and a node wins
	`CREATE TABLE IF NOT EXISTS storage_repair (
       store TEXT NOT NULL, key TEXT NOT NULL, node TEXT NOT NULL, op TEXT NOT NULL, since INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
       next_at INTEGER NOT NULL DEFAULT 0, last_error TEXT NOT NULL DEFAULT '', PRIMARY KEY (store, key, node))`,
	`CREATE INDEX IF NOT EXISTS storage_repair_due ON storage_repair (next_at)`,
	// the blocks of an upload as the module received them: the digest it made of the bytes and their number; the core compares them with what the shim reported before it completes
	`CREATE TABLE IF NOT EXISTS storage_parts (
       store TEXT NOT NULL, key TEXT NOT NULL, upload TEXT NOT NULL, part INTEGER NOT NULL, sha256 TEXT NOT NULL, size INTEGER NOT NULL, written_at INTEGER NOT NULL,
       PRIMARY KEY (store, key, upload, part))`,
	// an upload that has begun and not been completed or aborted: what the sweep of orphan blocks looks at
	`CREATE TABLE IF NOT EXISTS storage_uploads (
       store TEXT NOT NULL, key TEXT NOT NULL, upload TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY (store, key, upload))`,
	// the blocks of objects that are the same bytes (deduplication): one row, one directory of blocks on the nodes, `refs` objects that point to it. Written in the transaction of the object that
	// takes or leaves the reference, so that the count is never ahead of or behind the rows; a set with no reference is removed by the worker.
	`CREATE TABLE IF NOT EXISTS storage_sets (
       store TEXT NOT NULL, cid TEXT NOT NULL, owner TEXT NOT NULL, generation TEXT NOT NULL, size INTEGER NOT NULL, block_size INTEGER NOT NULL, blocks TEXT NOT NULL, plain TEXT NOT NULL,
       enc INTEGER NOT NULL DEFAULT 0, refs INTEGER NOT NULL DEFAULT 0, zero_since INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, PRIMARY KEY (store, cid))`,
	`CREATE INDEX IF NOT EXISTS storage_sets_free ON storage_sets (refs, zero_since)`,
	// the limits of a tenant in a store (0: no limit); what a tenant holds is counted from storage_objects
	`CREATE TABLE IF NOT EXISTS storage_quotas (
       store TEXT NOT NULL, tenant TEXT NOT NULL, max_bytes INTEGER NOT NULL DEFAULT 0, max_objects INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL, PRIMARY KEY (store, tenant))`,
	// a table that nothing is ever written to: a statement that must stop a transaction when a condition does not hold inserts a NULL into it (`INSERT INTO storage_guard (upload, cond) SELECT NULL, 1 WHERE <not ok>`),
	// the NOT NULL fails and names the column, and rqlite rolls the whole transaction back (a commit of an object uses `upload` so that an upload the sweep has already claimed cannot become an object, and `cond` so that an If-Match or If-None-Match is decided by the transaction that writes)
	`CREATE TABLE IF NOT EXISTS storage_guard (upload INTEGER NOT NULL, cond INTEGER NOT NULL)`,
	// a job that only one replica of the module does at a time
	`CREATE TABLE IF NOT EXISTS storage_lease (name TEXT PRIMARY KEY, holder TEXT NOT NULL, until INTEGER NOT NULL)`,
}

// columns added to a table that an earlier version made: (table, column, definition)
var columns = [][3]string{
	{"storage_objects", "generation", "TEXT NOT NULL DEFAULT ''"},
	{"storage_objects", "block_size", "INTEGER NOT NULL DEFAULT 0"},
	{"storage_objects", "blocks", "TEXT NOT NULL DEFAULT '[]'"},
	{"storage_objects", "enc", "INTEGER NOT NULL DEFAULT 0"},        // the id of the key the blocks are sealed with; 0: not sealed
	{"storage_objects", "content_type", "TEXT NOT NULL DEFAULT ''"}, // as the writer named it
	{"storage_objects", "meta", "TEXT NOT NULL DEFAULT '{}'"},       // the metadata the writer gave (a JSON object of text)
	{"storage_objects", "deleted_at", "INTEGER NOT NULL DEFAULT 0"}, // when it was put in the trash (soft delete); 0: it is there
	{"storage_objects", "cid", "TEXT NOT NULL DEFAULT ''"},          // the set of blocks it points to (deduplication); '': its own blocks, in `generation`
	{"storage_guard", "quota", "INTEGER NOT NULL DEFAULT 1"},        // NULL stops a transaction that would take a tenant over its limits
	{"storage_repair", "rev", "INTEGER NOT NULL DEFAULT 1"},         // the number of the last replacement of the task; a worker that settles a task names the revision it worked, so that a task that was replaced meanwhile (in the same second too) is not taken for the old one
	{"storage_uploads", "content_type", "TEXT NOT NULL DEFAULT ''"},
	{"storage_uploads", "meta", "TEXT NOT NULL DEFAULT '{}'"},
	{"storage_uploads", "one_call", "INTEGER NOT NULL DEFAULT 0"},  // 1: the row of a write in one call, which the sweep looks at while it goes on; 0: an upload in parts (the list of uploads of S3 has those only)
	{"storage_parts", "stored_sha256", "TEXT NOT NULL DEFAULT ''"}, // of the block as stored (sealed); sha256 stays that of what the shim sent, which the core compares
	{"storage_parts", "stored_size", "INTEGER NOT NULL DEFAULT 0"},
	{"storage_parts", "enc", "INTEGER NOT NULL DEFAULT 0"},
	{"storage_parts", "md5", "TEXT NOT NULL DEFAULT ''"},   // MD5 of the part as the writer sent it (hex): what the ETag of a multipart object of S3 is made of; '' for a part written before this column
	{"storage_objects", "md5", "TEXT NOT NULL DEFAULT ''"}, // MD5 of the whole body, when the write saw it all (the ETag of S3 for an object written in one call); '' otherwise
	{"storage_sets", "md5", "TEXT NOT NULL DEFAULT ''"},
	{"storage_sets", "scope", "TEXT NOT NULL DEFAULT ''"},  // who may share the set: the tenant, or '' for the whole store
	{"storage_sets", "digest", "TEXT NOT NULL DEFAULT ''"}, // SHA-256 of the whole object, when the write knew it ('': a set made by a multipart upload, or by 0.5.0); a link names a set by it
}

// indexes on columns that are added after the tables are made
var lateIndexes = []string{
	`CREATE INDEX IF NOT EXISTS storage_sets_digest ON storage_sets (store, scope, digest, size)`,
	// the reconcile asks by generation which directories of blocks the database knows
	`CREATE INDEX IF NOT EXISTS storage_objects_generation ON storage_objects (store, generation)`,
	`CREATE INDEX IF NOT EXISTS storage_sets_generation ON storage_sets (store, generation)`,
	`CREATE INDEX IF NOT EXISTS storage_uploads_generation ON storage_uploads (store, upload)`,
}

// Migrate makes the tables and adds the columns that are missing; it can be run any number of times.
func Migrate(ctx context.Context, c *rq.Client) error {
	stmts := make([]rq.Stmt, len(ddl))
	for i, s := range ddl {
		stmts[i] = rq.S(s)
	}
	if _, err := c.Exec(ctx, true, stmts...); err != nil {
		return err
	}
	for _, col := range columns {
		has := func() (bool, error) {
			rows, err := c.Query(ctx, rq.S(fmt.Sprintf("SELECT count(*) FROM pragma_table_info('%s') WHERE name = ?", col[0]), col[1]))
			if err != nil {
				return false, err
			}
			return len(rows) == 1 && rq.Int(rows[0][0]) > 0, nil
		}
		ok, err := has()
		if err != nil {
			return err
		}
		if ok {
			continue
		}
		if _, err := c.Exec(ctx, false, rq.S(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", col[0], col[1], col[2]))); err != nil {
			// a node of rqlite that sends a call on to the leader tries it at least twice by itself: when the first try was applied and lost its answer, the second is refused with "duplicate
			// column name". The column is there, which is what was asked for; any other error is still one.
			if ok, qerr := has(); qerr != nil || !ok {
				return err
			}
		}
	}
	for _, ix := range lateIndexes {
		if _, err := c.Exec(ctx, false, rq.S(ix)); err != nil {
			return err
		}
	}
	return nil
}
