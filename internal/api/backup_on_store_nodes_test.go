package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zystem/blobgate/internal/backup"
	"github.com/zystem/blobgate/internal/store"
)

// docs/backup.md says that the backups may lie on the very nodes of a store (the same directories). That holds only while the check from outside and the repair leave `_backup/` alone: a file that is
// in no directory of blocks is reported by the reconcile and never removed, and the repair works from rows of the database only. This test is what keeps it true: a backup is written to the directories
// of the nodes of a store, the files are made old, the reconcile runs with `apply` and a `min_age` of 0, the repair passes, and the backup must still be there, whole, and the objects untouched.
func TestBackupOnTheNodesOfAStoreSurvivesReconcileAndRepair(t *testing.T) {
	r := newRig(t, nil)
	r.mirror(0)
	body := pattern(3000)
	r.put("acme/keep", body)
	var specs []store.NodeSpec
	for _, n := range r.nodes {
		sp, err := store.ParseRemote(":local:" + n)
		if err != nil {
			t.Fatal(err)
		}
		specs = append(specs, sp)
	}
	cfg := backup.Config{Nodes: specs, Key: "a-random-key-of-more-than-16-chars", RqliteURL: os.Getenv("BLOBGATE_RQLITE_URL")}
	ctx := context.Background()
	man, err := backup.Backup(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var written []string // every file of the backup, on both nodes
	old := time.Now().Add(-72 * time.Hour)
	for _, n := range r.nodes {
		dir := filepath.Join(n, "_backup", "rqlite")
		if _, err := os.Stat(filepath.Join(dir, man.ID)); err != nil {
			t.Fatalf("the backup is not under %s: %v", n, err)
		}
		var all []string // the files and the directories, listed first and made old afterwards (a walk that changes what it walks is what gosec G122 warns of)
		err := filepath.Walk(filepath.Join(n, "_backup"), func(p string, i os.FileInfo, e error) error {
			if e == nil {
				all = append(all, p)
				if !i.IsDir() {
					written = append(written, p)
				}
			}
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range all {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(written) == 0 {
		t.Fatal("the backup wrote no file")
	}
	w := r.worker("w", nil)
	_, _ = w.Lease(ctx, "repair")
	for _, q := range []string{"", "?apply", "?apply&min_age=0"} {
		code, data := r.admin("POST", "/v1/admin/stores/main:reconcile"+q, nil)
		var rep struct {
			Strays  []any `json:"strays"`
			Unknown int   `json:"unknown_files"`
			Queued  int   `json:"queued"`
		}
		if code != 200 || json.Unmarshal(data, &rep) != nil {
			t.Fatalf("reconcile %q: %d %s", q, code, data)
		}
		if len(rep.Strays) != 0 || rep.Queued != 0 || rep.Unknown < len(written)/len(r.nodes) {
			t.Fatalf("reconcile %q took the backup for a stray or missed it: %s", q, data)
		}
		w.Pass(ctx)
	}
	for _, p := range written {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("a file of the backup is gone: %v", err)
		}
	}
	if _, err := backup.Verify(ctx, cfg, man.ID); err != nil {
		t.Fatalf("the backup does not verify after the reconcile and the repair: %v", err)
	}
	if list, err := backup.List(ctx, cfg); err != nil || len(list) != 1 || list[0].ID != man.ID {
		t.Fatalf("the backups on the nodes: %v %v", list, err)
	}
	if c, d := r.get("acme/keep", 0, 2999); c != 206 || string(d) != string(body) {
		t.Fatal("the object was touched")
	}
}
