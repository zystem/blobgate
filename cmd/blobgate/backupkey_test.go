package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zystem/blobgate/internal/backup"
	"github.com/zystem/blobgate/internal/rq"
)

func put(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const testBackupKey = "a-backup-key-kept-in-hsmgate-0123456789"

func clearBackupEnv(t *testing.T) {
	t.Helper()
	clearSealEnv(t)
	for _, n := range []string{"BLOBGATE_BACKUP_KEY", "BLOBGATE_BACKUP_KEY_FILE", "BLOBGATE_BACKUP_KEY_SEALED", "BLOBGATE_BACKUP_KEY_SEALED_FILE", "BLOBGATE_BACKUP_NODES", "BLOBGATE_BACKUP_NODES_SEALED",
		"BLOBGATE_BACKUP_NODES_SEALED_FILE", "BLOBGATE_HSMGATE_BACKUP_CONTEXT"} {
		t.Setenv(n, "")
	}
}

func wrapBackupKey(t *testing.T, key string) string {
	t.Helper()
	t.Setenv("BLOBGATE_BACKUP_KEY", key)
	out, errOut, code := captureOut(t, func() int { return backupKeyCommand([]string{"wrap"}) })
	sealed := strings.TrimSpace(out)
	if code != 0 || !strings.HasPrefix(sealed, "vault:v1:") || strings.Contains(sealed, key) || errOut != "" {
		t.Fatalf("wrap: %d %q %q", code, out, errOut)
	}
	t.Setenv("BLOBGATE_BACKUP_KEY", "")
	return sealed
}

// The key of the backups: in the clear, or the ciphertext that hsmgate opens; both is refused; the context is not the one of the secrets of the stores.
func TestBackupKeyText(t *testing.T) {
	stub := stubHsmgate(t)
	ctx := context.Background()
	clearBackupEnv(t)
	t.Setenv("BLOBGATE_HSMGATE_URL", stub.URL)
	t.Setenv("BLOBGATE_HSMGATE_KEY", "k")

	t.Setenv("BLOBGATE_BACKUP_KEY", testBackupKey)
	if got, err := backupKeyText(ctx); err != nil || got != testBackupKey {
		t.Fatalf("in the clear: %q %v", got, err)
	}
	t.Setenv("BLOBGATE_BACKUP_KEY", "")
	if got, err := backupKeyText(ctx); err != nil || got != "" {
		t.Fatalf("none: %q %v", got, err)
	}

	sealed := wrapBackupKey(t, testBackupKey)
	t.Setenv("BLOBGATE_BACKUP_KEY_SEALED", sealed)
	if got, err := backupKeyText(ctx); err != nil || got != testBackupKey {
		t.Fatalf("sealed: %q %v", got, err)
	}
	t.Setenv("BLOBGATE_BACKUP_KEY", testBackupKey)
	if _, err := backupKeyText(ctx); err == nil || !strings.Contains(err.Error(), "both set") {
		t.Fatalf("both: %v", err)
	}
	t.Setenv("BLOBGATE_BACKUP_KEY", "")

	// another context does not open it
	t.Setenv("BLOBGATE_HSMGATE_BACKUP_CONTEXT", "blobgate/other|")
	if _, err := backupKeyText(ctx); err == nil || !strings.Contains(err.Error(), "BLOBGATE_BACKUP_KEY_SEALED") {
		t.Fatalf("another context: %v", err)
	}
	t.Setenv("BLOBGATE_HSMGATE_BACKUP_CONTEXT", "")

	// the key of the secrets of the stores, sealed with its own context, is not opened as the key of the backups, and the other way round
	t.Setenv("BLOBGATE_SEAL_KEY", testBackupKey)
	out, code := capture(t, func() int { return sealKeyCommand([]string{"wrap"}) })
	if code != 0 {
		t.Fatalf("seal-key wrap: %d %s", code, out)
	}
	t.Setenv("BLOBGATE_BACKUP_KEY_SEALED", strings.TrimSpace(out))
	if _, err := backupKeyText(ctx); err == nil {
		t.Fatal("the sealed key of the stores was opened as the key of the backups")
	}

	// a key that is too short, and a missing hsmgate
	t.Setenv("BLOBGATE_BACKUP_KEY_SEALED", sealed)
	t.Setenv("BLOBGATE_HSMGATE_URL", "")
	if _, err := backupKeyText(ctx); err == nil {
		t.Fatal("no hsmgate address was accepted")
	}
	t.Setenv("BLOBGATE_BACKUP_KEY", "short")
	if _, code := capture(t, func() int { return backupKeyCommand([]string{"wrap"}) }); code != 2 {
		t.Fatalf("wrap of a short key: %d", code)
	}
	if _, code := capture(t, func() int { return backupKeyCommand(nil) }); code != 2 {
		t.Fatal("no argument")
	}
}

// The backups with the key in hsmgate, whole: wrap, seal the list under it, back up, export (the Secret holds the ciphertext), and restore from the exported values alone.
func TestBackupKeyInHsmgateEndToEnd(t *testing.T) {
	rqURL := startRqlite(t)
	stub := stubHsmgate(t)
	dir := t.TempDir()
	clearBackupEnv(t)
	t.Setenv("BLOBGATE_HSMGATE_URL", stub.URL)
	t.Setenv("BLOBGATE_HSMGATE_KEY", "k")
	t.Setenv("BLOBGATE_RQLITE_URL", rqURL)

	sealedKey := wrapBackupKey(t, testBackupKey)
	t.Setenv("BLOBGATE_BACKUP_KEY_SEALED", sealedKey)
	list := `[{"remote":":local:` + filepath.Join(dir, "n1") + `"},{"remote":":local:` + filepath.Join(dir, "n2") + `"}]`
	listFile := filepath.Join(dir, "nodes.json")
	put(t, listFile, list)
	out, errOut, code := captureOut(t, func() int { return backupNodesCommand([]string{"seal", "-file", listFile}) })
	sealedNodesText := strings.TrimSpace(out)
	if code != 0 || errOut != "" {
		t.Fatalf("seal: %d %q %q", code, out, errOut)
	}
	// the list is sealed under the text of the key that hsmgate holds
	if back, err := backup.OpenNodes(testBackupKey, sealedNodesText); err != nil || string(back) != list {
		t.Fatalf("%q %v", back, err)
	}
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", sealedNodesText)

	c := rq.New(rqURL)
	ctx := context.Background()
	if _, err := c.Exec(ctx, false, rq.S("CREATE TABLE zz (a TEXT)"), rq.S("INSERT INTO zz VALUES ('kept')")); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return backupCommand("backup", nil) }); code != 0 || !strings.Contains(out, "sealed=true") {
		t.Fatalf("backup: %d %s", code, out)
	}
	if out, code := capture(t, func() int { return backupCommand("verify", nil) }); code != 0 || !strings.HasPrefix(out, "ok") {
		t.Fatalf("verify: %d %s", code, out)
	}

	expo, errOut, code := captureOut(t, func() int { return backupNodesCommand([]string{"export"}) })
	if code != 0 {
		t.Fatalf("export: %d %q %q", code, expo, errOut)
	}
	if strings.Contains(expo, testBackupKey) {
		t.Fatalf("the key is in the output in the clear:\n%s", expo)
	}
	docs := parseDocs(t, expo)
	if len(docs) != 2 || docs[0].StringData["nodes"] != sealedNodesText || docs[1].StringData["keySealed"] != sealedKey || docs[1].StringData["key"] != "" {
		t.Fatalf("what the documents hold: %+v", docs)
	}

	// restore with what was exported and nothing else
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", "")
	t.Setenv("BLOBGATE_BACKUP_KEY_SEALED", "")
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED_FILE", put(t, filepath.Join(dir, "nodes"), docs[0].StringData["nodes"]))
	t.Setenv("BLOBGATE_BACKUP_KEY_SEALED_FILE", put(t, filepath.Join(dir, "keysealed"), docs[1].StringData["keySealed"]))
	if _, err := c.Exec(ctx, false, rq.S("DELETE FROM zz")); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return backupCommand("restore", []string{"-force"}) }); code != 0 || !strings.HasPrefix(out, "restored") {
		t.Fatalf("restore: %d %s", code, out)
	}
	if rows, _ := c.Query(ctx, rq.S("SELECT a FROM zz")); len(rows) != 1 || rq.Str(rows[0][0]) != "kept" {
		t.Fatalf("the data is not back: %v", rows)
	}

	// with hsmgate gone the key cannot be opened: nothing is read, and the words say why
	stub.Close()
	if out, code := capture(t, func() int { return backupCommand("backups", nil) }); code != 2 || !strings.Contains(out, "BLOBGATE_BACKUP_KEY_SEALED") {
		t.Fatalf("hsmgate gone: %d %s", code, out)
	}
}

// With the real hsmgate (`hsmgate dev`, with and without require_post_quantum).
func TestBackupKeyWithARealHsmgate(t *testing.T) {
	for _, requirePQ := range []bool{false, true} {
		t.Run("require_post_quantum="+map[bool]string{false: "false", true: "true"}[requirePQ], func(t *testing.T) {
			h := startHsmgate(t, requirePQ)
			clearBackupEnv(t)
			for k, v := range h.env() {
				t.Setenv(k, v)
			}
			t.Setenv("BLOBGATE_HSMGATE_BACKUP_CONTEXT", "demo/blobgate-backup-key|") // the key "demo-ctx" takes contexts that begin with demo/
			sealed := wrapBackupKey(t, testBackupKey)
			t.Setenv("BLOBGATE_BACKUP_KEY_SEALED", sealed)
			if got, err := backupKeyText(t.Context()); err != nil || got != testBackupKey {
				t.Fatalf("open: %q %v", got, err)
			}
			// the context of the stores' secrets is another one: it does not open this
			t.Setenv("BLOBGATE_HSMGATE_BACKUP_CONTEXT", hsmContext)
			if _, err := backupKeyText(t.Context()); err == nil {
				t.Error("opened with the context of the secrets of the stores")
			}
			// a context that the policy does not allow is refused by hsmgate
			t.Setenv("BLOBGATE_HSMGATE_BACKUP_CONTEXT", "other/context|")
			t.Setenv("BLOBGATE_BACKUP_KEY", testBackupKey)
			t.Setenv("BLOBGATE_BACKUP_KEY_SEALED", "")
			if out, code := capture(t, func() int { return backupKeyCommand([]string{"wrap"}) }); code != 1 || !strings.Contains(out, "backup-key:") {
				t.Errorf("a context that is not allowed: %d %s", code, out)
			}
		})
	}
}
