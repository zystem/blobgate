package main

// Tests of the program as a process, with a real rqlite of its own (Docker): a writer that is killed with SIGKILL in the middle of a block, and two replicas of which the one that holds the lease is
// killed. BLOBGATE_DOCKER_TESTS=1 runs them.

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/zystem/blobgate/internal/auth"
	"github.com/zystem/blobgate/internal/rq"
	"github.com/zystem/blobgate/internal/rqtest"
)

const (
	secret = "the-secret-of-shard-001-process-test"
	adminT = "an-admin-token-for-the-process-test"
)

// A port for a server of a test: free now, and below the range the kernel takes the ports of outgoing connections from (32768 and up), so that a connection of another test cannot take it before it is
// used. The packages of tests run side by side and each has its own stretch: here 20000..22999.
var (
	portMu sync.Mutex
	portAt = mrand.IntN(3000) //nolint:gosec // test: a random port to avoid a clash, not a secret
)

func freePort(t *testing.T) int {
	t.Helper()
	portMu.Lock()
	defer portMu.Unlock()
	for range 3000 {
		portAt++
		p := 20000 + portAt%3000
		if l, err := net.Listen("tcp", fmt.Sprintf(":%d", p)); err == nil {
			_ = l.Close()
			return p
		}
	}
	t.Fatal("no free port")
	return 0
}

// startRqlite starts a cluster of two rqlite nodes of the test's own and gives the address in front of it (internal/rqtest): never a single node, which has no forwarding to a leader.
func startRqlite(t *testing.T) string {
	if os.Getenv("BLOBGATE_DOCKER_TESTS") != "1" {
		t.Skip("BLOBGATE_DOCKER_TESTS=1 runs the tests of the program as a process")
	}
	c, err := rqtest.Start(rqtest.Options{Nodes: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c.URL
}

var builtBinary string

func binary(t *testing.T) string {
	if builtBinary != "" {
		return builtBinary
	}
	dir, err := os.MkdirTemp("", "blobgate-bin")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "blobgate")
	cmd := exec.Command("go", "build", "-o", bin, ".") //nolint:gosec // test: the program and its arguments are fixed by the test
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	builtBinary = bin
	return bin
}

type proc struct {
	cmd  *exec.Cmd
	port int
	log  *bytes.Buffer
}

func startModule(t *testing.T, rqURL string, env ...string) *proc {
	t.Helper()
	p := &proc{port: freePort(t), log: &bytes.Buffer{}}
	p.cmd = exec.Command(binary(t)) //nolint:gosec // test: the program and its arguments are fixed by the test
	p.cmd.Env = append(os.Environ(), "BLOBGATE_RQLITE_URL="+rqURL, fmt.Sprintf("BLOBGATE_PORT=%d", p.port), "BLOBGATE_SHIM_PORT=0",
		"BLOBGATE_TENANTS=001="+secret, "BLOBGATE_ADMIN_TOKEN="+adminT, "BLOBGATE_SEAL_KEY=a-seal-key-for-the-process-test")
	p.cmd.Env = append(p.cmd.Env, env...)
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.cmd.Process.Kill(); _ = p.cmd.Wait() })
	for i := 0; i < 100; i++ {
		if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", p.port)); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				return p
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the module did not come up: %s", p.log)
	return nil
}

// kill9 ends the process with SIGKILL: nothing after it runs, no deferred call, no release of a lease.
func (p *proc) kill9(t *testing.T) {
	t.Helper()
	if err := p.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = p.cmd.Wait()
}

func (p *proc) url(path string) string { return fmt.Sprintf("http://127.0.0.1:%d%s", p.port, path) }

func (p *proc) call(method, path, query string, hdr map[string]string, body []byte) (int, []byte) {
	t := path
	if query != "" {
		t += "?" + query
	}
	req, _ := http.NewRequest(method, p.url(t), bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+auth.SignTarget(secret, "001", method, t, time.Now().Unix()))
	req.Header.Set("X-Blobgate-Tenant", "001")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (p *proc) register(t *testing.T, nodes ...string) {
	var ns []any
	for _, n := range nodes {
		ns = append(ns, map[string]any{"remote": ":local:" + n})
	}
	b, _ := json.Marshal(map[string]any{"kind": "mirror", "default": true, "min_acks": 1, "nodes": ns})
	req, _ := http.NewRequest("PUT", p.url("/v1/admin/stores/main"), bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+adminT)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("register: %v %v", err, resp)
	}
	_ = resp.Body.Close()
}

// registerDedup is register with the setting dedup.
func (p *proc) registerDedup(t *testing.T, mode string, nodes ...string) {
	var ns []any
	for _, n := range nodes {
		ns = append(ns, map[string]any{"remote": ":local:" + n})
	}
	b, _ := json.Marshal(map[string]any{"kind": "mirror", "default": true, "min_acks": 1, "dedup": mode, "nodes": ns})
	req, _ := http.NewRequest("PUT", p.url("/v1/admin/stores/main"), bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+adminT)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("register: %v %v", err, resp)
	}
	_ = resp.Body.Close()
}

func files(dir string) []string {
	var out []string
	_ = filepath.Walk(dir, func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

// slowPut starts a PUT of `size` bytes and sends only `sent` of them, then waits: the module is in the middle of a block.
func slowPut(t *testing.T, p *proc, key string, size, sent int) net.Conn {
	t.Helper()
	body := bytes.Repeat([]byte("z"), size)
	target := "/v1/stores/main/objects/" + key
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", p.port))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nX-Blobgate-Tenant: 001\r\nX-Content-SHA256: %s\r\nContent-Length: %d\r\n\r\n",
		target, auth.SignTarget(secret, "001", "PUT", target, time.Now().Unix()), sha(body), size)
	if _, err := conn.Write(body[:sent]); err != nil {
		t.Fatal(err)
	}
	return conn
}

func waitFor(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(within)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("not within %v: %s", within, what)
}

// DAT-004: the process is killed with SIGKILL in the middle of a block, of a new object and of the replacement of one; after the restart the object that was there is as it was, the one that was not is
// not, and the blocks that the dead writer left are found by the sweep and removed.
func TestKillNineInTheMiddleOfAWrite(t *testing.T) {
	rqURL := startRqlite(t)
	dir := t.TempDir()
	n1, n2 := filepath.Join(dir, "n1"), filepath.Join(dir, "n2")
	env := []string{"BLOBGATE_UPLOAD_TTL_SECONDS=2", "BLOBGATE_REPAIR_SECONDS=1", "BLOBGATE_REPAIR_RETRY_SECONDS=1"}
	p := startModule(t, rqURL, env...)
	p.register(t, n1, n2)
	keep := bytes.Repeat([]byte("k"), 70000)
	if code, d := p.call("PUT", "/v1/stores/main/objects/acme/keep", "", map[string]string{"X-Content-SHA256": sha(keep)}, keep); code != 200 {
		t.Fatalf("put %d %s", code, d)
	}
	before := files(n1)
	if len(before) != 1 {
		t.Fatalf("%v", before)
	}
	// two writers in the middle of a block of 8 MiB: a new key and a replacement of `keep`
	c1 := slowPut(t, p, "acme/new", 8<<20, 3<<20)
	c2 := slowPut(t, p, "acme/keep", 8<<20, 3<<20)
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()
	waitFor(t, "the partial blocks of the writers on the nodes", 10*time.Second, func() bool { return len(files(n1)) >= 3 })
	p.kill9(t)
	if len(files(n1)) < 3 {
		t.Fatalf("the crash left nothing to clean: %v", files(n1))
	}
	// a new process, on the same database and the same nodes
	p2 := startModule(t, rqURL, env...)
	waitFor(t, "the nodes hold only the block of `keep`", 30*time.Second, func() bool {
		a, b := files(n1), files(n2)
		return len(a) == 1 && len(b) <= 1 && a[0] == before[0]
	})
	if code, d := p2.call("GET", "/v1/stores/main/objects/acme/keep", "", map[string]string{"Range": "bytes=0-69999"}, nil); code != 206 || !bytes.Equal(d, keep) {
		t.Fatalf("keep after the crash: %d", code)
	}
	if code, _ := p2.call("GET", "/v1/stores/main/objects/acme/new", "", map[string]string{"Range": "bytes=0-9"}, nil); code != 404 {
		t.Fatalf("an object that was not fixed exists: %d", code)
	}
	// the worker takes a block off a node and then deletes its row of the repair queue: the files being gone does not yet say that the rows are, so the rows are waited for (and must go)
	db := rq.New(rqURL)
	for _, tb := range []string{"storage_uploads", "storage_parts", "storage_repair"} {
		waitFor(t, tb+" has no rows after the sweep", 30*time.Second, func() bool {
			rows, err := db.Query(context.Background(), rq.S("SELECT count(*) FROM "+tb))
			return err == nil && len(rows) == 1 && rq.Int(rows[0][0]) == 0
		})
	}
}

// Two replicas on one database: one holds the lease and does the repair; it is killed with SIGKILL (it lets go of nothing); the other takes the lease when it runs out and does the repair that is waiting.
func TestTheReplicaThatTakesOver(t *testing.T) {
	rqURL := startRqlite(t)
	dir := t.TempDir()
	n1, n2 := filepath.Join(dir, "n1"), filepath.Join(dir, "n2")
	env := []string{"BLOBGATE_LEASE_SECONDS=4", "BLOBGATE_REPAIR_SECONDS=1", "BLOBGATE_REPAIR_RETRY_SECONDS=1", "BLOBGATE_CHECK_SECONDS=3600"}
	a := startModule(t, rqURL, env...)
	a.register(t, n1, n2)
	db := rq.New(rqURL)
	holder := func() string {
		rows, err := db.Query(context.Background(), rq.S("SELECT holder FROM storage_lease WHERE name = 'repair' AND until > ?", time.Now().Unix()))
		if err != nil || len(rows) == 0 {
			return ""
		}
		return rq.Str(rows[0][0])
	}
	waitFor(t, "the first replica holds the lease", 15*time.Second, func() bool { return holder() != "" })
	first := holder()
	b := startModule(t, rqURL, env...)
	_ = b
	time.Sleep(3 * time.Second)
	if holder() != first {
		t.Fatal("the lease changed hands while its holder was alive")
	}
	// a write that one node misses: it is queued, and the replica that holds the lease will not be there to do it
	if err := os.Chmod(n2, 0o500); err != nil { //nolint:gosec // test: a read-only directory is the point of the test
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(n2, 0o750) }) //nolint:gosec // test: the mode of a directory that the test makes read-only and then restores
	body := bytes.Repeat([]byte("r"), 5000)
	if code, d := a.call("PUT", "/v1/stores/main/objects/acme/r", "", map[string]string{"X-Content-SHA256": sha(body)}, body); code != 200 {
		t.Fatalf("put with a node down: %d %s", code, d)
	}
	a.kill9(t)
	if err := os.Chmod(n2, 0o750); err != nil { //nolint:gosec // test: the mode of a directory that the test makes read-only and then restores
		t.Fatal(err)
	}
	waitFor(t, "the other replica holds the lease", 30*time.Second, func() bool { h := holder(); return h != "" && h != first })
	waitFor(t, "the block is given to the node that missed it", 30*time.Second, func() bool { return len(files(n2)) == 1 })
	// the file is on the node a moment before the worker takes the task out of the queue: wait for that, do not read the queue at once
	waitFor(t, "the repair queue is empty", 15*time.Second, func() bool {
		rows, err := db.Query(context.Background(), rq.S("SELECT count(*) FROM storage_repair"))
		return err == nil && len(rows) == 1 && rq.Int(rows[0][0]) == 0
	})
	if code, d := b.call("GET", "/v1/stores/main/objects/acme/r", "", map[string]string{"Range": "bytes=0-4999"}, nil); code != 206 || !bytes.Equal(d, body) {
		t.Fatalf("read through the replica that took over: %d", code)
	}
	_ = strings.TrimSpace
}

// The secrets can be files (NAME_FILE) and the ports can be TLS: the program starts with no secret in its environment, and answers on https with a certificate that a client verifies.
func TestSecretsFromFilesAndTLS(t *testing.T) {
	rqURL := startRqlite(t)
	dir := t.TempDir()
	put := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "blobgate-test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	kb, _ := x509.MarshalPKCS8PrivateKey(key)
	certFile := put("tls.crt", strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))))
	keyFile := put("tls.key", strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb}))))
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	p := &proc{port: freePort(t), log: &bytes.Buffer{}}
	s3Port := freePort(t)
	p.cmd = exec.Command(binary(t)) //nolint:gosec // test: the program and its arguments are fixed by the test
	p.cmd.Env = append(os.Environ(), "BLOBGATE_RQLITE_URL="+rqURL, fmt.Sprintf("BLOBGATE_PORT=%d", p.port), "BLOBGATE_SHIM_PORT=0", fmt.Sprintf("BLOBGATE_S3_PORT=%d", s3Port),
		"BLOBGATE_TENANTS=", "BLOBGATE_TENANTS_FILE="+put("shards", "001="+secret),
		"BLOBGATE_ADMIN_TOKEN=", "BLOBGATE_ADMIN_TOKEN_FILE="+put("admin", adminT),
		"BLOBGATE_SEAL_KEY=", "BLOBGATE_SEAL_KEY_FILE="+put("seal", "a-seal-key-for-the-file-test"),
		"BLOBGATE_TLS_CERT_FILE="+certFile, "BLOBGATE_TLS_KEY_FILE="+keyFile)
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.cmd.Process.Kill(); _ = p.cmd.Wait() })
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	waitFor(t, "the module answers on https", 20*time.Second, func() bool {
		resp, err := client.Get(fmt.Sprintf("https://127.0.0.1:%d/readyz", p.port))
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == 200
	})
	if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", p.port)); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("plain http was answered on a TLS port")
		}
	}
	if _, err := (&http.Client{}).Get(fmt.Sprintf("https://127.0.0.1:%d/readyz", p.port)); err == nil {
		t.Fatal("a client that does not trust the certificate was served")
	}
	// the S3 door is on TLS too: a signed call of the SDK over https is answered, plain http is not, and a client that does not trust the certificate is not served
	s3c := s3.NewFromConfig(aws.Config{Region: "eu-west-1", Credentials: credentials.NewStaticCredentialsProvider("001", auth.S3Secret(secret), ""), HTTPClient: client},
		func(o *s3.Options) {
			o.BaseEndpoint = aws.String(fmt.Sprintf("https://127.0.0.1:%d", s3Port))
			o.UsePathStyle = true
		})
	if _, err := s3c.ListBuckets(context.Background(), &s3.ListBucketsInput{}); err != nil {
		t.Fatalf("a signed call to the S3 door over https: %v", err)
	}
	if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", s3Port)); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("plain http was answered on the TLS port of the S3 door")
		}
	}
	if _, err := (&http.Client{}).Get(fmt.Sprintf("https://127.0.0.1:%d/healthz", s3Port)); err == nil {
		t.Fatal("a client that does not trust the certificate was served by the S3 door")
	}
	// the admin token read from its file is the one that works
	req, _ := http.NewRequest("GET", fmt.Sprintf("https://127.0.0.1:%d/v1/admin/stores", p.port), nil)
	req.Header.Set("Authorization", "Bearer "+adminT)
	if resp, err := client.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("admin with the token of the file: %v %v", err, resp)
	}
	// both the value and the file: refused at start, with words
	bad := exec.Command(binary(t)) //nolint:gosec // test: the program and its arguments are fixed by the test
	bad.Env = append(os.Environ(), "BLOBGATE_RQLITE_URL="+rqURL, "BLOBGATE_TENANTS=001="+secret, "BLOBGATE_SEAL_KEY=a-seal-key-for-the-file-test", "BLOBGATE_ADMIN_TOKEN=an-admin-token-for-the-test", "BLOBGATE_ADMIN_TOKEN_FILE="+put("admin2", adminT))
	if out, err := bad.CombinedOutput(); err == nil || !strings.Contains(string(out), "both set") {
		t.Fatalf("a value and a file together: %v %s", err, out)
	}
}

// A deployment with the old names of the settings (CINIM_STORAGE_*) starts and serves: nothing has to be renamed on the day of the update.
func TestOldNamesOfTheSettings(t *testing.T) {
	rqURL := startRqlite(t)
	p := &proc{port: freePort(t), log: &bytes.Buffer{}}
	p.cmd = exec.Command(binary(t)) //nolint:gosec // test: the program and its arguments are fixed by the test
	p.cmd.Env = append(os.Environ(), "CINIM_RQLITE_URL="+rqURL, fmt.Sprintf("CINIM_STORAGE_PORT=%d", p.port), "CINIM_STORAGE_SHIM_PORT=0",
		"CINIM_STORAGE_SHARDS=001="+secret, "CINIM_STORAGE_ADMIN_TOKEN="+adminT, "CINIM_STORAGE_SEAL_KEY=a-seal-key-for-the-old-names")
	p.cmd.Stdout, p.cmd.Stderr = p.log, p.log
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.cmd.Process.Kill(); _ = p.cmd.Wait() })
	waitFor(t, "the module answers", 20*time.Second, func() bool {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/readyz", p.port))
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == 200
	})
	req, _ := http.NewRequest("GET", p.url("/v1/admin/stores"), nil)
	req.Header.Set("Authorization", "Bearer "+adminT)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("admin with the old names: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if body, _ := io.ReadAll(resp.Body); resp.StatusCode != 200 {
		_ = p.cmd.Process.Kill() // the log is read after the program has ended: it is written by another goroutine until then
		_ = p.cmd.Wait()
		t.Fatalf("admin with the old names: %d %s\nthe log of the program:\n%s", resp.StatusCode, body, p.log.String())
	}
}

// The process is killed with SIGKILL while many writers write and delete objects of the same bytes (deduplication); after each restart the count of references is the number of rows, nothing points to a
// set that is gone, every object that is there reads as it was written, and when the objects are deleted the worker leaves nothing on the nodes and nothing in the tables.
func TestKillNineDuringDedupWrites(t *testing.T) {
	rqURL := startRqlite(t)
	dir := t.TempDir()
	n1, n2 := filepath.Join(dir, "n1"), filepath.Join(dir, "n2")
	env := []string{"BLOBGATE_UPLOAD_TTL_SECONDS=2", "BLOBGATE_REPAIR_SECONDS=1", "BLOBGATE_REPAIR_RETRY_SECONDS=1", "BLOBGATE_LEASE_SECONDS=4"}
	bodies := [][]byte{bytes.Repeat([]byte("layer one "), 30000), bytes.Repeat([]byte("layer two "), 31000)}
	db := rq.New(rqURL)
	count := func(q string) int64 {
		rows, err := db.Query(context.Background(), rq.S(q))
		if err != nil || len(rows) == 0 {
			return -1
		}
		return rq.Int(rows[0][0])
	}
	p := startModule(t, rqURL, env...)
	p.register(t, n1, n2)
	p.registerDedup(t, "tenant", n1, n2)
	for round := 0; round < 4; round++ {
		stop := make(chan struct{})
		done := make(chan struct{}, 12)
		for w := 0; w < 12; w++ {
			go func(w int) {
				defer func() { done <- struct{}{} }()
				for n := 0; ; n++ {
					select {
					case <-stop:
						return
					default:
					}
					key := fmt.Sprintf("acme/r/%d-%d", w, n%5)
					body := bodies[(w+n)%2]
					if n%3 == 2 {
						p.call("DELETE", "/v1/stores/main/objects/"+key, "", nil, nil)
					} else {
						p.call("PUT", "/v1/stores/main/objects/"+key, "", map[string]string{"X-Content-SHA256": sha(body)}, body)
					}
				}
			}(w)
		}
		time.Sleep(time.Duration(400+round*150) * time.Millisecond)
		p.kill9(t)
		close(stop)
		for w := 0; w < 12; w++ {
			<-done
		}
		p = startModule(t, rqURL, env...)
		waitFor(t, "the references are the rows, and the queues are empty", 60*time.Second, func() bool {
			bad := count("SELECT count(*) FROM storage_sets s WHERE s.refs != (SELECT count(*) FROM storage_objects o WHERE o.store = s.store AND o.cid = s.cid)")
			lost := count("SELECT count(*) FROM storage_objects WHERE cid != '' AND cid NOT IN (SELECT cid FROM storage_sets)")
			ok := bad == 0 && lost == 0 && count("SELECT count(*) FROM storage_uploads") == 0 && count("SELECT count(*) FROM storage_repair") == 0
			if !ok {
				t.Logf("round %d: bad refs %d, lost sets %d, uploads %d, repair %d", round, bad, lost, count("SELECT count(*) FROM storage_uploads"), count("SELECT count(*) FROM storage_repair"))
			}
			return ok
		})
		// a set that nothing points to is removed with its blocks; the blocks on the nodes are those of the sets that are left (one block each, on both nodes)
		waitFor(t, "the blocks on the nodes are those of the sets", 60*time.Second, func() bool {
			return count("SELECT count(*) FROM storage_sets WHERE refs <= 0") == 0 && int64(len(files(n1))) == count("SELECT count(*) FROM storage_sets") && len(files(n2)) == len(files(n1))
		})
		rows, _ := db.Query(context.Background(), rq.S("SELECT key FROM storage_objects WHERE deleted_at = 0"))
		for _, r := range rows {
			key := strings.TrimPrefix(rq.Str(r[0]), "001/")
			code, d := p.call("GET", "/v1/stores/main/objects/"+key, "", map[string]string{"Range": "bytes=0-9"}, nil)
			if code != 206 || (!bytes.Equal(d, bodies[0][:10]) && !bytes.Equal(d, bodies[1][:10])) {
				t.Fatalf("round %d: %s reads as %d %q", round, key, code, d)
			}
		}
	}
	// everything deleted: nothing is left on the nodes or in the tables
	rows, _ := db.Query(context.Background(), rq.S("SELECT key FROM storage_objects"))
	for _, r := range rows {
		if code, d := p.call("DELETE", "/v1/stores/main/objects/"+strings.TrimPrefix(rq.Str(r[0]), "001/"), "", nil, nil); code != 200 {
			t.Fatalf("delete: %d %s", code, d)
		}
	}
	waitFor(t, "an empty store", 60*time.Second, func() bool {
		return len(files(n1)) == 0 && len(files(n2)) == 0 && count("SELECT count(*) FROM storage_sets") == 0 && count("SELECT count(*) FROM storage_repair") == 0
	})
}
