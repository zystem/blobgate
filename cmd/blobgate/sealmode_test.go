package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stubHsmgate is a Transit face on a loopback address (plain http is accepted there): it keeps the context with the text, so that a wrong context does not open.
func stubHsmgate(t *testing.T) *httptest.Server { return stubHsmgateWith(t, nil) }

// stubHsmgateWith is stubHsmgate with a hook that sees each call first and may answer it (return true) with a status.
func stubHsmgateWith(t *testing.T, hook func(w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook != nil && hook(w, r) {
			return
		}
		var in struct{ Plaintext, Ciphertext, Context string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		aad, _ := base64.StdEncoding.DecodeString(in.Context)
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/transit/encrypt/"):
			p, _ := base64.StdEncoding.DecodeString(in.Plaintext)
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"ciphertext": "vault:v1:" + base64.StdEncoding.EncodeToString(append(append([]byte{}, aad...), append([]byte{0}, p...)...))}})
		case strings.HasPrefix(r.URL.Path, "/v1/transit/decrypt/"):
			b, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(in.Ciphertext, "vault:v1:"))
			c, p, ok := strings.Cut(string(b), "\x00")
			if !ok || c != string(aad) {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"errors":["cannot be opened"]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"plaintext": base64.StdEncoding.EncodeToString([]byte(p))}})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func clearSealEnv(t *testing.T) {
	t.Helper()
	for _, n := range []string{"BLOBGATE_SEAL_MODE", "BLOBGATE_SEAL_KEY", "BLOBGATE_SEAL_KEY_FILE", "BLOBGATE_SEAL_KEY_SEALED", "BLOBGATE_SEAL_KEY_SEALED_FILE", "BLOBGATE_HSMGATE_URL", "BLOBGATE_HSMGATE_KEY",
		"BLOBGATE_HSMGATE_CA", "BLOBGATE_HSMGATE_CERT", "BLOBGATE_HSMGATE_KEYFILE", "BLOBGATE_HSMGATE_CONTEXT", "BLOBGATE_HSMGATE_STORE_CONTEXT", "CINIM_STORAGE_SEAL_KEY"} {
		t.Setenv(n, "")
	}
}

func TestSealKeyTextByMode(t *testing.T) {
	stub := stubHsmgate(t)
	const key = "0123456789abcdef0123456789abcdef"
	ctx := context.Background()

	t.Run("local is the default and needs the key", func(t *testing.T) {
		clearSealEnv(t)
		if _, err := sealKeyText(ctx); err == nil {
			t.Error("no key at all was accepted")
		}
		t.Setenv("BLOBGATE_SEAL_KEY", key)
		if got, err := sealKeyText(ctx); err != nil || got != key {
			t.Errorf("local: %q %v", got, err)
		}
		t.Setenv("BLOBGATE_SEAL_KEY", "short")
		if _, err := sealKeyText(ctx); err == nil {
			t.Error("a key shorter than 16 characters was accepted")
		}
	})
	t.Run("the key from a file", func(t *testing.T) {
		clearSealEnv(t)
		f := filepath.Join(t.TempDir(), "k")
		if err := os.WriteFile(f, []byte(key+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BLOBGATE_SEAL_KEY_FILE", f)
		if got, err := sealKeyText(ctx); err != nil || got != key {
			t.Errorf("file: %q %v", got, err)
		}
	})
	t.Run("hsmgate-key opens the sealed key", func(t *testing.T) {
		clearSealEnv(t)
		t.Setenv("BLOBGATE_HSMGATE_URL", stub.URL)
		t.Setenv("BLOBGATE_HSMGATE_KEY", "k")
		t.Setenv("BLOBGATE_SEAL_KEY", key)
		out, code := capture(t, func() int { return sealKeyCommand([]string{"wrap"}) })
		out = strings.TrimSpace(out)
		if code != 0 || !strings.HasPrefix(out, "vault:v1:") || strings.Contains(out, key) {
			t.Fatalf("wrap: %d %q", code, out)
		}
		t.Setenv("BLOBGATE_SEAL_KEY", "")
		t.Setenv("BLOBGATE_SEAL_MODE", "hsmgate-key")
		t.Setenv("BLOBGATE_SEAL_KEY_SEALED", out)
		if got, err := sealKeyText(ctx); err != nil || got != key {
			t.Fatalf("hsmgate-key: %q %v", got, err)
		}
		// the same ciphertext with another context does not open: the context is part of it
		t.Setenv("BLOBGATE_HSMGATE_CONTEXT", "another/")
		if _, err := sealKeyText(ctx); err == nil {
			t.Error("a ciphertext opened with another context")
		}
	})
	t.Run("settings that contradict each other are refused", func(t *testing.T) {
		clearSealEnv(t)
		t.Setenv("BLOBGATE_HSMGATE_URL", stub.URL)
		t.Setenv("BLOBGATE_HSMGATE_KEY", "k")
		for name, env := range map[string]map[string]string{
			"sealed key in local mode":      {"BLOBGATE_SEAL_KEY": key, "BLOBGATE_SEAL_KEY_SEALED": "vault:v1:x"},
			"plain key in hsmgate-key mode": {"BLOBGATE_SEAL_MODE": "hsmgate-key", "BLOBGATE_SEAL_KEY": key, "BLOBGATE_SEAL_KEY_SEALED": "vault:v1:x"},
			"no sealed key":                 {"BLOBGATE_SEAL_MODE": "hsmgate-key"},
			"unknown mode":                  {"BLOBGATE_SEAL_MODE": "nonsense", "BLOBGATE_SEAL_KEY": key},
			"a sealed text that is garbage": {"BLOBGATE_SEAL_MODE": "hsmgate-key", "BLOBGATE_SEAL_KEY_SEALED": "vault:v1:!!"},
		} {
			for _, n := range []string{"BLOBGATE_SEAL_MODE", "BLOBGATE_SEAL_KEY", "BLOBGATE_SEAL_KEY_SEALED"} {
				t.Setenv(n, env[n])
			}
			if got, err := sealKeyText(ctx); err == nil {
				t.Errorf("%s: accepted (%q)", name, got)
			}
		}
	})
	t.Run("wrap refuses a short key and prints nothing", func(t *testing.T) {
		clearSealEnv(t)
		t.Setenv("BLOBGATE_HSMGATE_URL", stub.URL)
		t.Setenv("BLOBGATE_HSMGATE_KEY", "k")
		t.Setenv("BLOBGATE_SEAL_KEY", "short")
		out, code := capture(t, func() int { return sealKeyCommand([]string{"wrap"}) })
		if code == 0 || strings.Contains(out, "vault:") {
			t.Errorf("wrap of a short key: %d %q", code, out)
		}
		if _, code := capture(t, func() int { return sealKeyCommand([]string{"unwrap"}) }); code != 2 {
			t.Errorf("an unknown subcommand: %d", code)
		}
	})
}
