package hsmgate

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type pki struct {
	dir                 string
	caPEM               []byte
	ca                  *x509.Certificate
	caKey               *ecdsa.PrivateKey
	serverCert          tls.Certificate
	clientCert, clientK string // paths
	caFile              string
}

func newPKI(t *testing.T) *pki {
	t.Helper()
	p := &pki{dir: t.TempDir()}
	var err error
	p.caKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &p.caKey.PublicKey, p.caKey)
	if err != nil {
		t.Fatal(err)
	}
	p.ca, _ = x509.ParseCertificate(der)
	p.caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	p.caFile = filepath.Join(p.dir, "ca.pem")
	if err := os.WriteFile(p.caFile, p.caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	leaf := func(cn string, usage x509.ExtKeyUsage, serial int64) (tls.Certificate, []byte, []byte) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tm := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			ExtKeyUsage: []x509.ExtKeyUsage{usage}, KeyUsage: x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
		d, err := x509.CreateCertificate(rand.Reader, tm, p.ca, &k.PublicKey, p.caKey)
		if err != nil {
			t.Fatal(err)
		}
		kd, _ := x509.MarshalECPrivateKey(k)
		cp := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})
		kp := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd})
		c, err := tls.X509KeyPair(cp, kp)
		if err != nil {
			t.Fatal(err)
		}
		return c, cp, kp
	}
	p.serverCert, _, _ = leaf("hsmgate", x509.ExtKeyUsageServerAuth, 2)
	_, cp, kp := leaf("blobgate", x509.ExtKeyUsageClientAuth, 3)
	p.clientCert, p.clientK = filepath.Join(p.dir, "client.pem"), filepath.Join(p.dir, "client.key")
	if err := os.WriteFile(p.clientCert, cp, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.clientK, kp, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// fake is a Transit face that seals by reversing the text (so that a test can tell sealed from plain) and binds the context into the ciphertext.
type fake struct {
	srv     *httptest.Server
	calls   atomic.Int32
	curve   atomic.Uint32
	version atomic.Uint32
	// fail says what to answer for the first calls: status (0: serve), and the headers
	fail    func(n int32) (status int, retryable, after string)
	clients atomic.Int32
}

func newFake(t *testing.T, p *pki) *fake {
	t.Helper()
	f := &fake{}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := f.calls.Add(1)
		if r.TLS != nil {
			f.curve.Store(uint32(r.TLS.CurveID))
			f.version.Store(uint32(r.TLS.Version))
			if len(r.TLS.PeerCertificates) > 0 && r.TLS.PeerCertificates[0].Subject.CommonName == "blobgate" {
				f.clients.Add(1)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if f.fail != nil {
			if st, retry, after := f.fail(n); st != 0 {
				if retry != "" {
					w.Header().Set("X-Hsmgate-Retryable", retry)
				}
				if after != "" {
					w.Header().Set("Retry-After", after)
				}
				w.WriteHeader(st)
				_, _ = w.Write([]byte(`{"errors":["no"]}`))
				return
			}
		}
		var in struct{ Plaintext, Ciphertext, Context string }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || r.Method != http.MethodPut {
			w.WriteHeader(400)
			return
		}
		ctxBytes, _ := base64.StdEncoding.DecodeString(in.Context)
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/transit/encrypt/k1"):
			plain, _ := base64.StdEncoding.DecodeString(in.Plaintext)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ciphertext": "vault:v1:" + base64.StdEncoding.EncodeToString([]byte(string(ctxBytes)+"#"+reverse(string(plain)))), "key_version": 1}})
		case strings.HasPrefix(r.URL.Path, "/v1/transit/decrypt/k1"):
			body, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(in.Ciphertext, "vault:v1:"))
			c, rest, _ := strings.Cut(string(body), "#")
			if c != string(ctxBytes) {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"errors":["the ciphertext cannot be opened with this context"]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"plaintext": base64.StdEncoding.EncodeToString([]byte(reverse(rest)))}})
		default:
			w.WriteHeader(404)
		}
	}))
	pool := x509.NewCertPool()
	pool.AddCert(p.ca)
	f.srv.TLS = &tls.Config{Certificates: []tls.Certificate{p.serverCert}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS13}
	f.srv.StartTLS()
	t.Cleanup(f.srv.Close)
	return f
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

func (p *pki) config(f *fake) Config {
	return Config{URL: f.srv.URL, Key: "k1", CAFile: p.caFile, CertFile: p.clientCert, KeyFile: p.clientK, Wait: time.Millisecond}
}

func TestSealAndOpenOverMutualTLS13(t *testing.T) {
	p := newPKI(t)
	f := newFake(t, p)
	c, err := New(p.config(f))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	ct, err := c.Encrypt(ctx, "blobgate/seal-key/v1|", []byte("the seal key of the stores"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ct, "vault:v1:") || strings.Contains(ct, "the seal key") {
		t.Fatalf("the ciphertext: %q", ct)
	}
	plain, err := c.Decrypt(ctx, "blobgate/seal-key/v1|", ct)
	if err != nil || string(plain) != "the seal key of the stores" {
		t.Fatalf("Decrypt: %q %v", plain, err)
	}
	if f.clients.Load() == 0 {
		t.Error("the service saw no client certificate of blobgate")
	}
	if f.version.Load() != tls.VersionTLS13 {
		t.Errorf("TLS version %#x, want 1.3", f.version.Load())
	}
	// the exchange of keys is the hybrid one with ML-KEM that Go offers by default: hsmgate's tls.require_post_quantum asks for it
	if got := tls.CurveID(f.curve.Load()); got != tls.X25519MLKEM768 {
		t.Errorf("the key exchange was %v, want X25519MLKEM768", got)
	}
}

// A client that cannot do ML-KEM is what a service with require_post_quantum refuses; here the service is one that does refuse it, to show that the check above is not a coincidence.
func TestAServiceThatRequiresMLKEMRefusesAClientWithout(t *testing.T) {
	p := newPKI(t)
	f := newFake(t, p)
	f.srv.TLS.CurvePreferences = []tls.CurveID{tls.X25519MLKEM768}
	// the client of this package offers it by default and gets through
	c, _ := New(p.config(f))
	if _, err := c.Encrypt(context.Background(), "x|", []byte("a")); err != nil {
		t.Fatalf("the default client: %v", err)
	}
	// a client with only X25519 does not
	cert, err := tls.LoadX509KeyPair(p.clientCert, p.clientK)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(p.caPEM)
	old := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: pool, CurvePreferences: []tls.CurveID{tls.X25519}}}}
	if resp, err := old.Get(f.srv.URL); err == nil {
		resp.Body.Close()
		t.Fatal("a client with no ML-KEM got through a service that requires it: the test does not test what it says")
	}
}

func TestAWrongContextAndAWrongCertificateAreFinal(t *testing.T) {
	p := newPKI(t)
	f := newFake(t, p)
	c, _ := New(p.config(f))
	ct, err := c.Encrypt(context.Background(), "a|", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	before := f.calls.Load()
	_, err = c.Decrypt(context.Background(), "b|", ct)
	var e *Error
	if err == nil || !errors.As(err, &e) || e.Status != 400 || e.Retryable {
		t.Fatalf("wrong context: %v", err)
	}
	if f.calls.Load() != before+1 {
		t.Errorf("a final answer was tried %d times", f.calls.Load()-before)
	}
	// no client certificate the service trusts: the handshake fails and the client says so (it is tried again, as a service that is starting, and then given up)
	other := newPKI(t)
	cfg := p.config(f)
	cfg.CertFile, cfg.KeyFile, cfg.Tries = other.clientCert, other.clientK, 2
	c2, _ := New(cfg)
	if _, err := c2.Encrypt(context.Background(), "a|", []byte("x")); err == nil {
		t.Fatal("a certificate of another CA was accepted")
	}
}

func TestRetryableAnswersAreTriedAgainAndFinalOnesAreNot(t *testing.T) {
	p := newPKI(t)
	f := newFake(t, p)
	f.fail = func(n int32) (int, string, string) {
		if n <= 2 {
			return 503, "true", "" // locked, retryable
		}
		return 0, "", ""
	}
	c, _ := New(p.config(f))
	if _, err := c.Encrypt(context.Background(), "a|", []byte("x")); err != nil {
		t.Fatalf("two 503 then a good answer: %v", err)
	}
	if f.calls.Load() != 3 {
		t.Errorf("calls %d, want 3", f.calls.Load())
	}
	// 403 is final
	f2 := newFake(t, p)
	f2.fail = func(int32) (int, string, string) { return 403, "false", "" }
	c2, _ := New(p.config(f2))
	if _, err := c2.Encrypt(context.Background(), "a|", []byte("x")); err == nil || f2.calls.Load() != 1 {
		t.Fatalf("403: err %v, calls %d", err, f2.calls.Load())
	}
	// 503 for ever: given up after Tries
	f3 := newFake(t, p)
	f3.fail = func(int32) (int, string, string) { return 503, "true", "" }
	cfg := p.config(f3)
	cfg.Tries = 3
	c3, _ := New(cfg)
	if _, err := c3.Encrypt(context.Background(), "a|", []byte("x")); err == nil || f3.calls.Load() != 3 {
		t.Fatalf("503 for ever: err %v, calls %d", err, f3.calls.Load())
	}
	// the caller's context ends the tries
	f4 := newFake(t, p)
	f4.fail = func(int32) (int, string, string) { return 429, "true", "" }
	cfg = p.config(f4)
	cfg.Wait = time.Hour
	c4, _ := New(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c4.Encrypt(ctx, "a|", []byte("x")); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("a context that ended: err %v after %v", err, time.Since(start))
	}
}

func TestSettingsAreChecked(t *testing.T) {
	p := newPKI(t)
	for name, cfg := range map[string]Config{
		"no url":       {Key: "k"},
		"no key":       {URL: "https://h:1"},
		"plain remote": {URL: "http://hsm.example:8200", Key: "k"},
		"no cert":      {URL: "https://h:1", Key: "k"},
		"bad ca":       {URL: "https://h:1", Key: "k", CertFile: p.clientCert, KeyFile: p.clientK, CAFile: p.clientK},
		"bad scheme":   {URL: "ftp://h:1", Key: "k"},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := New(Config{URL: "http://127.0.0.1:1", Key: "k"}); err != nil {
		t.Errorf("plain http to a loopback address: %v", err)
	}
	if _, err := New(Config{URL: "http://[::1]:1", Key: "k"}); err != nil {
		t.Errorf("plain http to ::1: %v", err)
	}
}

func TestTransientErrorsAreTheOnesWaitingCures(t *testing.T) {
	p := newPKI(t)
	f := newFake(t, p)
	cfg := p.config(f)
	cfg.Tries = 2
	f.fail = func(int32) (int, string, string) { return 503, "true", "" }
	c, _ := New(cfg)
	_, err := c.Encrypt(context.Background(), "a|", []byte("x"))
	if !Transient(err) {
		t.Errorf("a locked service: not transient: %v", err)
	}
	f.fail = func(int32) (int, string, string) { return 403, "false", "" }
	_, err = c.Encrypt(context.Background(), "a|", []byte("x"))
	if err == nil || Transient(err) {
		t.Errorf("a refusal: %v", err)
	}
	// nothing listens: the service may be starting
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	cfg.URL = "https://" + addr
	c2, _ := New(cfg)
	_, err = c2.Encrypt(context.Background(), "a|", []byte("x"))
	if !Transient(err) {
		t.Errorf("no service: not transient: %v", err)
	}
	if Transient(nil) {
		t.Error("nil is transient")
	}
}
