package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/zystem/blobgate/internal/backup"
	"github.com/zystem/blobgate/internal/rq"
)

// captureOut is capture with the two streams apart: the YAML on the standard output must be read without the words for a person on the standard error.
func captureOut(t *testing.T, f func() int) (stdout, stderr string, code int) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	ro, wo, _ := os.Pipe()
	re, we, _ := os.Pipe()
	os.Stdout, os.Stderr = wo, we
	do, de := make(chan string), make(chan string)
	go func() { b, _ := io.ReadAll(ro); do <- string(b) }()
	go func() { b, _ := io.ReadAll(re); de <- string(b) }()
	code = f()
	_ = wo.Close()
	_ = we.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	return <-do, <-de, code
}

type exported struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Type       string            `yaml:"type"`
	StringData map[string]string `yaml:"stringData"`
	Metadata   struct {
		Name      string `yaml:"name"`
		Namespace string `yaml:"namespace"`
	} `yaml:"metadata"`
}

func sealedNodes(t *testing.T, key, list string) string {
	t.Helper()
	s, err := backup.SealNodes(key, []byte(list))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func parseDocs(t *testing.T, text string) []exported {
	t.Helper()
	var out []exported
	dec := yaml.NewDecoder(strings.NewReader(text))
	for {
		var d exported
		err := dec.Decode(&d)
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("the output is not YAML: %v\n%s", err, text)
		}
		out = append(out, d)
	}
}

// The settings of the backups are exported as two Secrets, and a restore works from them alone.
func TestBackupNodesExport(t *testing.T) {
	rqURL := startRqlite(t)
	dir := t.TempDir()
	list := `[{"remote":":local:` + filepath.Join(dir, "n1") + `"},{"remote":":local:` + filepath.Join(dir, "n2") + `","secrets":{"pass":"p: \"x\" #y"}}]`
	const key = "a-key-for-the-export-test: with 'quotes' and # a hash"
	nodes := sealedNodes(t, key, list)
	t.Setenv("BLOBGATE_RQLITE_URL", rqURL)
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", nodes)
	t.Setenv("BLOBGATE_BACKUP_KEY", key)
	export := func(args ...string) (string, int) {
		o, _, code := captureOut(t, func() int { return backupNodesCommand(append([]string{"export"}, args...)) })
		return o, code
	}

	// no backup yet: nothing is printed and the exit code says why
	if out, code := export(); code != 1 || out != "" {
		t.Fatalf("no backup: %d %q", code, out)
	}

	c := rq.New(rqURL)
	ctx := context.Background()
	if _, err := c.Exec(ctx, false, rq.S("CREATE TABLE zz (a TEXT)"), rq.S("INSERT INTO zz VALUES ('kept')")); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return backupCommand("backup", nil) }); code != 0 {
		t.Fatalf("backup: %d %s", code, out)
	}

	out, code := export("-namespace", "blob", "-name-nodes", "n.example", "-name-key", "k")
	if code != 0 {
		t.Fatalf("export: %d %s", code, out)
	}
	if strings.Contains(out, "#y") || strings.Contains(out, "local") {
		t.Fatalf("the nodes (or a password) are in the output in the clear:\n%s", out)
	}
	docs := parseDocs(t, out)
	if len(docs) != 2 {
		t.Fatalf("two documents expected: %d\n%s", len(docs), out)
	}
	for i, d := range docs {
		if d.APIVersion != "v1" || d.Kind != "Secret" || d.Type != "Opaque" || d.Metadata.Namespace != "blob" || len(d.StringData) != 1 {
			t.Errorf("document %d: %+v", i, d)
		}
	}
	if docs[0].Metadata.Name != "n.example" || docs[0].StringData["nodes"] != nodes || docs[1].Metadata.Name != "k" || docs[1].StringData["key"] != key {
		t.Fatalf("what the documents hold is not what was set: %+v", docs)
	}

	exportOnly(t, export, nodes, key)
	exportThenRestore(t, dir, docs, c, ctx)
}

func exportOnly(t *testing.T, export func(args ...string) (string, int), nodes, key string) {
	// -only, with the default names and no namespace
	out, code := export("-only", "key")
	if d := parseDocs(t, out); code != 0 || len(d) != 1 || d[0].Metadata.Name != "blobgate-backup-key" || d[0].Metadata.Namespace != "" || d[0].StringData["key"] != key {
		t.Fatalf("-only key: %d %s", code, out)
	}
	out, code = export("-only", "nodes")
	if d := parseDocs(t, out); code != 0 || len(d) != 1 || d[0].Metadata.Name != "blobgate-backup-nodes" || d[0].StringData["nodes"] != nodes {
		t.Fatalf("-only nodes: %d %s", code, out)
	}

}

func exportThenRestore(t *testing.T, dir string, docs []exported, c *rq.Client, ctx context.Context) {
	// a restore from what was exported and nothing else: the values go to files, the program reads them through _FILE
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", "")
	t.Setenv("BLOBGATE_BACKUP_KEY", "")
	put := func(name, v string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED_FILE", put("nodes", docs[0].StringData["nodes"]))
	t.Setenv("BLOBGATE_BACKUP_KEY_FILE", put("key", docs[1].StringData["key"]))
	if _, err := c.Exec(ctx, false, rq.S("DELETE FROM zz")); err != nil {
		t.Fatal(err)
	}
	if out, code := capture(t, func() int { return backupCommand("restore", []string{"-force"}) }); code != 0 || !strings.HasPrefix(out, "restored") {
		t.Fatalf("restore from the exported settings: %d %s", code, out)
	}
	if rows, _ := c.Query(ctx, rq.S("SELECT a FROM zz")); len(rows) != 1 || rq.Str(rows[0][0]) != "kept" {
		t.Fatalf("the data is not back: %v", rows)
	}
}

func TestBackupNodesExportRefusals(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BLOBGATE_RQLITE_URL", "http://127.0.0.1:1")
	t.Setenv("BLOBGATE_BACKUP_KEY", "a-key-for-the-refusals-test")
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", sealedNodes(t, "a-key-for-the-refusals-test", `[{"remote":":local:`+filepath.Join(dir, "n1")+`"}]`))
	for name, args := range map[string][]string{
		"no subcommand": {},
		"unknown":       {"import"},
		"bad -only":     {"export", "-only", "both"},
		"bad name":      {"export", "-name-key", "Not_A_Name"},
		"bad namespace": {"export", "-namespace", "a b"},
		"extra operand": {"export", "x"},
		"unknown flag":  {"export", "-nosuch"},
	} {
		if out, code := capture(t, func() int { return backupNodesCommand(args) }); code != 2 || bytes.Contains([]byte(out), []byte("kind: Secret")) {
			t.Errorf("%s: %d %s", name, code, out)
		}
	}
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", "")
	if _, code := capture(t, func() int { return backupNodesCommand([]string{"export"}) }); code != 2 {
		t.Error("no nodes must be refused with 2")
	}
}

// `backup-nodes seal`: the list in, the sealed text out; the text is what the program takes, and it holds no password.
func TestBackupNodesSeal(t *testing.T) {
	dir := t.TempDir()
	const key = "a-key-for-the-seal-command-test"
	t.Setenv("BLOBGATE_BACKUP_KEY", key)
	list := `[{"remote":":sftp,host=h,user=u:/b","secrets":{"pass":"a-password-in-the-list"}}]`
	f := filepath.Join(dir, "nodes.json")
	if err := os.WriteFile(f, []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := captureOut(t, func() int { return backupNodesCommand([]string{"seal", "-file", f}) })
	sealed := strings.TrimSpace(out)
	if code != 0 || errOut != "" || strings.Contains(sealed, "a-password") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	if back, err := backup.OpenNodes(key, sealed); err != nil || string(back) != list {
		t.Fatalf("%q %v", back, err)
	}
	// the standard input is read when there is no -file
	r, w, _ := os.Pipe()
	_, _ = w.WriteString(list)
	_ = w.Close()
	old := os.Stdin
	os.Stdin = r
	out, _, code = captureOut(t, func() int { return backupNodesCommand([]string{"seal"}) })
	os.Stdin = old
	if _, err := backup.OpenNodes(key, strings.TrimSpace(out)); code != 0 || err != nil {
		t.Fatalf("stdin: %d %q %v", code, out, err)
	}
	// a list that is not one, a missing file and a missing key are refused, and nothing is printed
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{"), 0o600)
	for name, args := range map[string][]string{"not a list": {"seal", "-file", bad}, "no file": {"seal", "-file", filepath.Join(dir, "none")}, "operand": {"seal", "x"}} {
		if out, _, code := captureOut(t, func() int { return backupNodesCommand(args) }); code != 2 || out != "" {
			t.Errorf("%s: %d %q", name, code, out)
		}
	}
	t.Setenv("BLOBGATE_BACKUP_KEY", "")
	if out, _, code := captureOut(t, func() int { return backupNodesCommand([]string{"seal", "-file", f}) }); code != 2 || out != "" {
		t.Errorf("no key: %d %q", code, out)
	}
}
