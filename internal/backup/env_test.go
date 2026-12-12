package backup

import (
	"context"
	"strings"
	"testing"
)

const testKey = "a-key-of-sixteen-chars"

func sealedList(t *testing.T, key, list string) string {
	t.Helper()
	s, err := SealNodes(key, []byte(list))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFromEnv(t *testing.T) {
	t.Setenv("BLOBGATE_BACKUP_NODES", "")
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", "")
	if Configured() {
		t.Fatal("configured with no nodes")
	}
	if _, err := FromEnv("http://r"); err == nil {
		t.Fatal("no nodes accepted")
	}
	t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", sealedList(t, testKey, `[{"remote":":sftp,host=h,user=u:/b","secrets":{"pass":"x"}},{"backend":"local","path":"/tmp/x","options":{"copy_links":"false"}}]`))
	t.Setenv("BLOBGATE_BACKUP_KEY", testKey)
	t.Setenv("BLOBGATE_BACKUP_KEEP", "3")
	t.Setenv("BLOBGATE_BACKUP_MIN_ACKS", "1")
	c, err := FromEnv("http://r")
	if err != nil || !Configured() || len(c.Nodes) != 2 || c.Nodes[0].Backend != "sftp" || c.Nodes[0].Options["host"] != "h" || c.Secrets.Nodes[0]["pass"] != "x" || c.Nodes[1].Path != "/tmp/x" || c.Keep != 3 || c.MinAcks != 1 || c.Key != testKey {
		t.Fatalf("%+v %v", c, err)
	}
	good := sealedList(t, testKey, `[{"remote":":local:/tmp/x"}]`)
	for name, env := range map[string]map[string]string{
		"a short key":       {"BLOBGATE_BACKUP_KEY": "short"},
		"another key":       {"BLOBGATE_BACKUP_KEY": "another-key-of-sixteen"},
		"no key":            {"BLOBGATE_BACKUP_KEY": ""},
		"keep not a number": {"BLOBGATE_BACKUP_KEEP": "many"},
		"negative acks":     {"BLOBGATE_BACKUP_MIN_ACKS": "-1"},
		"not sealed":        {"BLOBGATE_BACKUP_NODES_SEALED": `[{"remote":":local:/tmp/x"}]`},
		"damaged":           {"BLOBGATE_BACKUP_NODES_SEALED": good[:len(good)-4] + "AAAA"},
		"the old variable":  {"BLOBGATE_BACKUP_NODES": `[{"remote":":local:/tmp/x"}]`},
	} {
		t.Setenv("BLOBGATE_BACKUP_NODES", "")
		t.Setenv("BLOBGATE_BACKUP_NODES_SEALED", good)
		t.Setenv("BLOBGATE_BACKUP_KEEP", "")
		t.Setenv("BLOBGATE_BACKUP_MIN_ACKS", "")
		t.Setenv("BLOBGATE_BACKUP_KEY", testKey)
		for k, v := range env {
			t.Setenv(k, v)
		}
		if _, err := FromEnv("http://r"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSealNodes(t *testing.T) {
	list := `[{"remote":":sftp,host=h,user=u:/b","secrets":{"pass":"a-password"}}]`
	a, b := sealedList(t, testKey, list), sealedList(t, testKey, list)
	if a == b || strings.Contains(a, "a-password") || strings.Contains(a, "sftp") {
		t.Fatalf("sealed text is not sealed or not random: %s", a)
	}
	if back, err := OpenNodes(testKey, a); err != nil || string(back) != list {
		t.Fatalf("%q %v", back, err)
	}
	if _, err := OpenNodes("another-key-of-sixteen", a); err == nil || !strings.Contains(err.Error(), "BLOBGATE_BACKUP_KEY") {
		t.Fatalf("another key: %v", err)
	}
	for _, bad := range []string{"", "bbn1.", "bbn1.!!", "plain"} {
		if _, err := OpenNodes(testKey, bad); err == nil {
			t.Errorf("%q opened", bad)
		}
	}
	if _, err := SealNodes("short", []byte(list)); err == nil {
		t.Error("a short key")
	}
	for _, bad := range []string{"{", `[{"remote":"plain/path"}]`} {
		if _, err := SealNodes(testKey, []byte(bad)); err == nil {
			t.Errorf("%q sealed", bad)
		}
	}
}

func TestMirrorRefusals(t *testing.T) {
	if _, err := (Config{}).mirror(context.Background()); err == nil || !strings.Contains(err.Error(), "BLOBGATE_BACKUP_NODES_SEALED") {
		t.Fatalf("no nodes: %v", err)
	}
}
