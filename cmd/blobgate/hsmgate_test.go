package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These tests run the real hsmgate (`hsmgate dev`: a software token, a CA of its own and a client certificate; NOT for real keys). They need its binary: BLOBGATE_HSMGATE_BIN=/path/to/hsmgate
// (build it from a checkout of https://github.com/zystem/hsmgate). Without it they are skipped and say so: the tests of internal/hsmgate and TestSealKeyTextByMode run against stand-ins only.

const hsmContext = "demo/blobgate-seal-key|" // the key "demo-ctx" of `hsmgate dev` takes contexts that begin with demo/

type hsmDev struct {
	dir  string
	port int
	cmd  *exec.Cmd
	log  *bytes.Buffer
}

func hsmgateBinary(t *testing.T) string {
	t.Helper()
	b := os.Getenv("BLOBGATE_HSMGATE_BIN")
	if b == "" {
		t.Skip("BLOBGATE_HSMGATE_BIN is not set: the tests with a real hsmgate did not run")
	}
	return b
}

func (h *hsmDev) start(t *testing.T, bin string) {
	t.Helper()
	h.log = &bytes.Buffer{}
	h.cmd = exec.Command(bin, "dev", "-listen", fmt.Sprintf("127.0.0.1:%d", h.port), "-dir", h.dir) // #nosec G204 -- the binary of the test, named by the person who runs it
	h.cmd.Stdout, h.cmd.Stderr = h.log, h.log
	if err := h.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// ready when it accepts a connection (its output is read only after it has ended: os/exec writes to the buffer from another goroutine)
	for i := 0; i < 100; i++ {
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", h.port), 200*time.Millisecond); err == nil {
			c.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	h.stop()
	t.Fatalf("hsmgate did not start: %s", h.log)
}

func (h *hsmDev) stop() {
	if h.cmd != nil && h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
		_ = h.cmd.Wait()
		h.cmd = nil
	}
}

// startHsmgate starts `hsmgate dev` in a new directory; with requirePQ it is started a second time with `tls.require_post_quantum: true` in its configuration.
func startHsmgate(t *testing.T, requirePQ bool) *hsmDev {
	t.Helper()
	bin := hsmgateBinary(t)
	h := &hsmDev{dir: filepath.Join(t.TempDir(), "d"), port: freePort(t)}
	h.start(t, bin)
	t.Cleanup(h.stop)
	if requirePQ {
		h.stop()
		cfgPath := filepath.Join(h.dir, "hsmgate.yaml")
		cfg, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(cfg, []byte("\ntls:\n")) {
			t.Fatalf("no tls section in %s", cfg)
		}
		cfg = bytes.Replace(cfg, []byte("\ntls:\n"), []byte("\ntls:\n  require_post_quantum: true\n"), 1)
		if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
			t.Fatal(err)
		}
		h.start(t, bin)
	}
	return h
}

func (h *hsmDev) env() map[string]string {
	return map[string]string{
		"BLOBGATE_HSMGATE_URL":     fmt.Sprintf("https://127.0.0.1:%d", h.port),
		"BLOBGATE_HSMGATE_KEY":     "demo-ctx",
		"BLOBGATE_HSMGATE_CA":      filepath.Join(h.dir, "clients", "ca.pem"),
		"BLOBGATE_HSMGATE_CERT":    filepath.Join(h.dir, "clients", "demo.pem"),
		"BLOBGATE_HSMGATE_KEYFILE": filepath.Join(h.dir, "clients", "demo.key"),
		"BLOBGATE_HSMGATE_CONTEXT": hsmContext,
	}
}

// groups returns the tls_group of every line of the audit log of the calls of the transit face.
func (h *hsmDev) groups(t *testing.T) []string {
	t.Helper()
	f, err := os.Open(filepath.Join(h.dir, "audit.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var line struct {
			Face     string `json:"face"`
			Op       string `json:"op"`
			Result   string `json:"result"`
			TLSGroup string `json:"tls_group"`
		}
		if json.Unmarshal(sc.Bytes(), &line) == nil && line.Face == "transit" && (line.Op == "encrypt" || line.Op == "decrypt") {
			out = append(out, line.Op+" "+line.Result+" "+line.TLSGroup)
		}
	}
	return out
}

func TestSealKeyWithARealHsmgate(t *testing.T) {
	for _, requirePQ := range []bool{false, true} {
		t.Run(fmt.Sprintf("require_post_quantum=%v", requirePQ), func(t *testing.T) {
			h := startHsmgate(t, requirePQ)
			clearSealEnv(t)
			for k, v := range h.env() {
				t.Setenv(k, v)
			}
			const key = "a-seal-key-for-hsmgate-0123456789"
			t.Setenv("BLOBGATE_SEAL_KEY", key)
			out, code := capture(t, func() int { return sealKeyCommand([]string{"wrap"}) })
			sealed := strings.TrimSpace(out)
			if code != 0 || !strings.HasPrefix(sealed, "vault:v1:") || strings.Contains(sealed, key) {
				t.Fatalf("wrap: %d %q", code, out)
			}
			t.Setenv("BLOBGATE_SEAL_KEY", "")
			t.Setenv("BLOBGATE_SEAL_MODE", "hsmgate-key")
			t.Setenv("BLOBGATE_SEAL_KEY_SEALED", sealed)
			got, err := sealKeyText(t.Context())
			if err != nil || got != key {
				t.Fatalf("open: %q %v", got, err)
			}
			// another context: the service refuses, and says it is final
			t.Setenv("BLOBGATE_HSMGATE_CONTEXT", "demo/another|")
			if _, err := sealKeyText(t.Context()); err == nil {
				t.Error("opened with another context")
			}
			// the audit says which key exchange each call used: the hybrid one with ML-KEM
			lines := h.groups(t)
			if len(lines) < 3 {
				t.Fatalf("the audit has %d lines of encrypt/decrypt: %v", len(lines), lines)
			}
			for _, l := range lines {
				if !strings.Contains(l, "MLKEM") {
					t.Errorf("a call without ML-KEM: %q", l)
				}
			}
			t.Logf("audit: %v", lines)
			// with require_post_quantum a client that offers no ML-KEM cannot connect: so the setting was in force, and the calls above went over the hybrid exchange because ours offers it
			if requirePQ {
				cert, err := tls.LoadX509KeyPair(h.env()["BLOBGATE_HSMGATE_CERT"], h.env()["BLOBGATE_HSMGATE_KEYFILE"])
				if err != nil {
					t.Fatal(err)
				}
				pem, _ := os.ReadFile(h.env()["BLOBGATE_HSMGATE_CA"])
				pool := x509.NewCertPool()
				pool.AppendCertsFromPEM(pem)
				conn, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", h.port), &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: pool, CurvePreferences: []tls.CurveID{tls.X25519}})
				if err == nil {
					conn.Close()
					t.Error("a client with no ML-KEM connected to a service with require_post_quantum")
				}
			}
		})
	}
}

// A real process: the stores are written with BLOBGATE_SEAL_KEY, the key is put into hsmgate, and the program starts again with no BLOBGATE_SEAL_KEY and reads what it wrote: the rows of the
// database are the same, only where the key is kept has changed. With a sealed key of another text the store does not open.
func TestTheProgramStartsWithTheKeyInHsmgate(t *testing.T) {
	hsmgateBinary(t)
	rq := startRqlite(t)
	h := startHsmgate(t, true)
	nodes := []string{t.TempDir(), t.TempDir()}
	const key = "the-seal-key-moved-into-hsmgate-0123"

	first := startModule(t, rq, "BLOBGATE_SEAL_KEY="+key)
	first.register(t, nodes...)
	body := []byte("an object that was written with the key in the environment")
	if code, out := first.call("PUT", "/v1/stores/main/objects/001/k.txt", "", nil, body); code != 200 && code != 201 {
		t.Fatalf("PUT: %d %s", code, out)
	}
	_ = first.cmd.Process.Kill()
	_ = first.cmd.Wait()

	clearSealEnv(t)
	for k, v := range h.env() {
		t.Setenv(k, v)
	}
	t.Setenv("BLOBGATE_SEAL_KEY", key)
	out, code := capture(t, func() int { return sealKeyCommand([]string{"wrap"}) })
	sealed := strings.TrimSpace(out)
	if code != 0 {
		t.Fatalf("wrap: %d %s", code, out)
	}
	hsm := []string{"BLOBGATE_SEAL_KEY=", "BLOBGATE_SEAL_MODE=hsmgate-key", "BLOBGATE_SEAL_KEY_SEALED=" + sealed}
	for k, v := range h.env() {
		hsm = append(hsm, k+"="+v)
	}
	second := startModule(t, rq, hsm...)
	code2, data := second.call("GET", "/v1/stores/main/objects/001/k.txt", "", nil, nil)
	_ = second.cmd.Process.Kill()
	_ = second.cmd.Wait() // the log is read after the process has ended
	if code2 != 200 || !bytes.Equal(data, body) {
		t.Fatalf("GET with the key in hsmgate: %d %q\nlog: %s", code2, data, second.log)
	}
	if strings.Contains(second.log.String(), key) || strings.Contains(second.log.String(), sealed) {
		t.Error("the key or its ciphertext is in the log")
	}

	// a key of another text in hsmgate: the program starts (it cannot know), and the store does not open
	t.Setenv("BLOBGATE_SEAL_KEY", "another-seal-key-wrapped-0123456789")
	out, code = capture(t, func() int { return sealKeyCommand([]string{"wrap"}) })
	other := strings.TrimSpace(out)
	if code != 0 {
		t.Fatalf("wrap of the other key: %d %s", code, out)
	}
	wrong := startModule(t, rq, append(hsm[:2:2], append([]string{"BLOBGATE_SEAL_KEY_SEALED=" + other}, hsm[3:]...)...)...)
	code3, _ := wrong.call("GET", "/v1/stores/main/objects/001/k.txt", "", nil, nil)
	_ = wrong.cmd.Process.Kill()
	_ = wrong.cmd.Wait()
	if code3 == 200 {
		t.Errorf("a store opened with a key that is not the one that sealed it\nlog: %s", wrong.log)
	}
}
