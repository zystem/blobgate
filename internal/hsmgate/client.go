// Package hsmgate is the client of the Transit face of hsmgate (https://github.com/zystem/hsmgate): it seals a short secret with a key that stays on the token of the service and opens
// it again. It is the standard library only: TLS 1.3 with a client certificate, and no group of the key exchange is named, so that the hybrid one with ML-KEM that Go offers by default is
// agreed when the service takes it (hsmgate's `tls.require_post_quantum` refuses a client without it). The signatures of the certificates are not post-quantum.
//
// What the service answers is read as hsmgate documents it (api/openapi.yaml there): `PUT /v1/transit/encrypt/<key>` and `decrypt/<key>` with a JSON body, the context in base64, the
// ciphertext `vault:v<N>:...`; an error is `{"errors": [...]}` and the header `X-Hsmgate-Retryable` says whether trying again can help.
package hsmgate

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config says where the service is and who we are to it.
type Config struct {
	URL      string // https://host:port; plain http only for a loopback address (a test, a service on the same machine)
	Key      string // the name of the key in the configuration of hsmgate
	CAFile   string // the CA that signed the certificate of the service (PEM); empty: the system's roots
	CertFile string // our client certificate (PEM)
	KeyFile  string // its private key (PEM)
	// Tries is how many times a call that the service called retryable (or that did not reach it) is made; 0 is DefaultTries.
	Tries int
	// Wait is the pause before the second try, doubled for each next one; 0 is one second.
	Wait time.Duration
	// Timeout is the time of one call; 0 is 15 seconds.
	Timeout time.Duration
}

// DefaultTries is how many times a call is made when it fails in a way that trying again can help.
const DefaultTries = 4

// maxAnswer is how much of an answer is read: an answer of the service is a few hundred bytes.
const maxAnswer = 1 << 20

// Client talks to one hsmgate with one key.
type Client struct {
	cfg  Config
	base string
	http *http.Client
}

// Error is an answer of the service that is not 200.
type Error struct {
	Status     int
	Messages   []string
	Retryable  bool
	retryAfter time.Duration
}

func (e *Error) Error() string {
	msg := strings.Join(e.Messages, "; ")
	if e.Status == 0 { // no answer: the call did not reach the service, or its answer was cut
		return "hsmgate: " + msg
	}
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("hsmgate answered %d: %s", e.Status, msg)
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Transient says whether an error is one that waiting can cure: the service said it is retryable (locked, busy), or a call did not reach it (it is down or starting).
func Transient(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Retryable
}

// New checks the settings and makes the client. It does not call the service.
func New(cfg Config) (*Client, error) {
	if cfg.URL == "" {
		return nil, errors.New("BLOBGATE_HSMGATE_URL is not set")
	}
	if cfg.Key == "" {
		return nil, errors.New("BLOBGATE_HSMGATE_KEY is not set")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("BLOBGATE_HSMGATE_URL is not an address of the form https://host:port: %q", cfg.URL)
	}
	if u.Scheme == "http" && !loopback(u.Hostname()) {
		return nil, errors.New("BLOBGATE_HSMGATE_URL: plain http is accepted for a loopback address only; use https with a client certificate")
	}
	tr := &http.Transport{
		// MinVersion only: no CurvePreferences, so that the default of Go, with the hybrid exchange that has ML-KEM, is what is offered.
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS13},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConns:          2,
		IdleConnTimeout:       60 * time.Second,
	}
	if u.Scheme == "https" {
		if cfg.CertFile == "" || cfg.KeyFile == "" {
			return nil, errors.New("BLOBGATE_HSMGATE_CERT and BLOBGATE_HSMGATE_KEYFILE are not set: hsmgate answers clients with a certificate only")
		}
		cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("the client certificate of hsmgate: %w", err)
		}
		tr.TLSClientConfig.Certificates = []tls.Certificate{cert}
		if cfg.CAFile != "" {
			pem, err := os.ReadFile(cfg.CAFile)
			if err != nil {
				return nil, fmt.Errorf("BLOBGATE_HSMGATE_CA: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pem) {
				return nil, errors.New("BLOBGATE_HSMGATE_CA holds no certificate")
			}
			tr.TLSClientConfig.RootCAs = pool
		}
	}
	if cfg.Tries <= 0 {
		cfg.Tries = DefaultTries
	}
	if cfg.Wait <= 0 {
		cfg.Wait = time.Second
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &Client{cfg: cfg, base: strings.TrimRight(cfg.URL, "/"), http: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Close drops the idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

type request struct {
	Plaintext  string `json:"plaintext,omitempty"`
	Ciphertext string `json:"ciphertext,omitempty"`
	Context    string `json:"context,omitempty"`
}

type answer struct {
	Data struct {
		Ciphertext string `json:"ciphertext"`
		Plaintext  string `json:"plaintext"`
	} `json:"data"`
	Errors []string `json:"errors"`
}

// Encrypt seals plain under the latest version of the key; aad is the context of the Transit API, bound into the ciphertext (hsmgate checks it against the prefixes the key allows).
func (c *Client) Encrypt(ctx context.Context, aad string, plain []byte) (string, error) {
	if len(plain) == 0 {
		return "", errors.New("hsmgate: nothing to seal")
	}
	a, err := c.call(ctx, "encrypt", request{Plaintext: base64.StdEncoding.EncodeToString(plain), Context: base64.StdEncoding.EncodeToString([]byte(aad))})
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(a.Data.Ciphertext, "vault:v") {
		return "", errors.New("hsmgate: the answer has no ciphertext")
	}
	return a.Data.Ciphertext, nil
}

// Decrypt opens a ciphertext that Encrypt gave, with the same aad (context).
func (c *Client) Decrypt(ctx context.Context, aad, ciphertext string) ([]byte, error) {
	a, err := c.call(ctx, "decrypt", request{Ciphertext: ciphertext, Context: base64.StdEncoding.EncodeToString([]byte(aad))})
	if err != nil {
		return nil, err
	}
	plain, err := base64.StdEncoding.DecodeString(a.Data.Plaintext)
	if err != nil || len(plain) == 0 {
		return nil, errors.New("hsmgate: the answer has no plaintext")
	}
	return plain, nil
}

// call makes one operation, again when the service says trying again can help (503, 429, or a call that did not reach it), at most Tries times and never past the context.
func (c *Client) call(ctx context.Context, op string, body request) (answer, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return answer{}, err
	}
	target := c.base + "/v1/transit/" + op + "/" + url.PathEscape(c.cfg.Key)
	wait := c.cfg.Wait
	var last error
	for try := 1; try <= c.cfg.Tries; try++ {
		a, retry, err := c.once(ctx, target, raw)
		if err == nil {
			return a, nil
		}
		last = err
		if !retry || try == c.cfg.Tries {
			break
		}
		var e *Error
		if errors.As(err, &e) && e.retryAfter > 0 {
			wait = max(wait, e.retryAfter)
		}
		select {
		case <-ctx.Done():
			return answer{}, fmt.Errorf("%w (gave up: %v)", last, ctx.Err())
		case <-time.After(wait):
		}
		wait *= 2
	}
	return answer{}, last
}

func (c *Client) once(parent context.Context, target string, raw []byte) (answer, bool, error) {
	ctx, cancel := context.WithTimeout(parent, c.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(raw))
	if err != nil {
		return answer{}, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// the call did not get an answer: the service may be down or restarting, so try again; the text names no secret (the URL has none)
		return answer{}, parent.Err() == nil, &Error{Messages: []string{err.Error()}, Retryable: parent.Err() == nil}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return answer{}, parent.Err() == nil, &Error{Messages: []string{"reading the answer: " + err.Error()}, Retryable: parent.Err() == nil}
	}
	var a answer
	_ = json.Unmarshal(data, &a)
	if resp.StatusCode == http.StatusOK {
		return a, false, nil
	}
	e := &Error{Status: resp.StatusCode, Messages: a.Errors}
	switch resp.Header.Get("X-Hsmgate-Retryable") {
	case "true":
		e.Retryable = true
	case "false":
	default: // a proxy or an older service sent none: only what is passing by its status
		e.Retryable = resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusGatewayTimeout
	}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s <= 60 {
		e.retryAfter = time.Duration(s) * time.Second
	}
	return a, e.Retryable, e
}
