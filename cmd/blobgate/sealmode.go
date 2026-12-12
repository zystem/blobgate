package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/zystem/blobgate/internal/envfile"
	"github.com/zystem/blobgate/internal/hsmgate"
	"github.com/zystem/blobgate/internal/seal"
)

// Where the secrets of the stores in the database are sealed (BLOBGATE_SEAL_MODE, docs/configuration.md).
const (
	sealModeLocal       = "local"        // with a key of the program: BLOBGATE_SEAL_KEY
	sealModeHsmgateKey  = "hsmgate-key"  // the same key, kept in hsmgate: BLOBGATE_SEAL_KEY_SEALED is what hsmgate gave when the key was put there, and it opens it at the start
	sealModeHsmgateRows = "hsmgate-rows" // each secret is sealed by hsmgate itself: no key of the secrets in the program
)

// sealKeyContext is the context hsmgate binds into the sealed key (mode hsmgate-key): a key that hsmgate lets this client open only with a context that begins with it (`aad.allow` there). The
// operator may name another with BLOBGATE_HSMGATE_CONTEXT; a ciphertext made with one context is opened only with the same one.
const sealKeyContext = "blobgate/seal-key/v1|"

// storeContext is the prefix of the context of a sealed row (mode hsmgate-rows): the name of the store follows it, so that a row copied to another store does not open. BLOBGATE_HSMGATE_STORE_CONTEXT
// names another prefix.
const storeContext = "blobgate/store/v1|"

const minSealKey = 16

// hsmgateClient makes the client of hsmgate from the settings. tries is how many times a call that hsmgate calls retryable is made (0: the default of the client).
func hsmgateClient(tries int) (*hsmgate.Client, error) {
	return hsmgate.New(hsmgate.Config{
		URL:      envfile.Lookup("BLOBGATE_HSMGATE_URL"),
		Key:      envfile.Lookup("BLOBGATE_HSMGATE_KEY"),
		CAFile:   envfile.Lookup("BLOBGATE_HSMGATE_CA"),
		CertFile: envfile.Lookup("BLOBGATE_HSMGATE_CERT"),
		KeyFile:  envfile.Lookup("BLOBGATE_HSMGATE_KEYFILE"),
		Tries:    tries,
	})
}

func keyContext() string {
	if v := envfile.Lookup("BLOBGATE_HSMGATE_CONTEXT"); v != "" {
		return v
	}
	return sealKeyContext
}

func rowContext() string {
	if v := envfile.Lookup("BLOBGATE_HSMGATE_STORE_CONTEXT"); v != "" {
		return v
	}
	return storeContext
}

func sealMode() string {
	if m := envfile.Lookup("BLOBGATE_SEAL_MODE"); m != "" {
		return m
	}
	return sealModeLocal
}

// sealKeyText gives the text the key of the stores' secrets is made of, in the modes that have one (local, hsmgate-key). It refuses settings that contradict each other rather than choose one: which
// of two keys is meant is not for the program to guess.
func sealKeyText(ctx context.Context) (string, error) {
	mode := sealMode()
	plain, err := envfile.Get("BLOBGATE_SEAL_KEY")
	if err != nil {
		return "", err
	}
	sealed, err := envfile.Get("BLOBGATE_SEAL_KEY_SEALED")
	if err != nil {
		return "", err
	}
	switch mode {
	case sealModeLocal:
		if sealed != "" {
			return "", errors.New("BLOBGATE_SEAL_KEY_SEALED is set and BLOBGATE_SEAL_MODE is local: set BLOBGATE_SEAL_MODE=hsmgate-key to open it with hsmgate, or remove it")
		}
		if len(plain) < minSealKey {
			return "", errors.New("BLOBGATE_SEAL_KEY is shorter than 16 characters")
		}
		return plain, nil
	case sealModeHsmgateKey:
		if plain != "" {
			return "", errors.New("BLOBGATE_SEAL_KEY is set and BLOBGATE_SEAL_MODE is hsmgate-key: the key must not be in the environment in the clear; remove BLOBGATE_SEAL_KEY (or use BLOBGATE_SEAL_MODE=local)")
		}
		if sealed == "" {
			return "", errors.New("BLOBGATE_SEAL_MODE is hsmgate-key and BLOBGATE_SEAL_KEY_SEALED is not set (`blobgate seal-key wrap` makes it)")
		}
		c, err := hsmgateClient(0)
		if err != nil {
			return "", err
		}
		defer c.Close()
		text, err := c.Decrypt(ctx, keyContext(), sealed)
		if err != nil {
			return "", fmt.Errorf("opening BLOBGATE_SEAL_KEY_SEALED with hsmgate: %w", err)
		}
		if len(text) < minSealKey {
			return "", errors.New("the key that hsmgate opened is shorter than 16 characters: BLOBGATE_SEAL_KEY_SEALED is not what `blobgate seal-key wrap` made")
		}
		return string(text), nil
	default:
		return "", fmt.Errorf("BLOBGATE_SEAL_MODE is %q: local, hsmgate-key or hsmgate-rows", mode)
	}
}

// buildSealer makes what seals and opens the secrets of the stores, by the mode. In hsmgate-rows it tries hsmgate once with a value of its own, so that a wrong key, context or grant stops the
// program at the start and not at the first request of a store.
func buildSealer(ctx context.Context) (seal.Sealer, error) {
	if sealMode() != sealModeHsmgateRows {
		text, err := sealKeyText(ctx)
		if err != nil {
			return nil, err
		}
		return seal.Local{Keys: seal.Key(text)}, nil
	}
	sealed, err := envfile.Get("BLOBGATE_SEAL_KEY_SEALED")
	if err != nil {
		return nil, err
	}
	if sealed != "" {
		return nil, errors.New("BLOBGATE_SEAL_KEY_SEALED is set and BLOBGATE_SEAL_MODE is hsmgate-rows: in this mode hsmgate seals each secret itself; remove it")
	}
	plain, err := envfile.Get("BLOBGATE_SEAL_KEY")
	if err != nil {
		return nil, err
	}
	var local *seal.Keys
	if plain != "" {
		if len(plain) < minSealKey {
			return nil, errors.New("BLOBGATE_SEAL_KEY is shorter than 16 characters")
		}
		k := seal.Key(plain)
		local = &k
	}
	// two tries, not four: a request waits for them, and the registry does not ask again for a few seconds after a failure
	c, err := hsmgateClient(2)
	if err != nil {
		return nil, err
	}
	h := seal.Hsmgate{Client: c, Context: rowContext(), Local: local}
	const probe = "blobgate start probe"
	sealedProbe, err := h.Seal(ctx, "_probe", probe)
	if err != nil {
		return nil, fmt.Errorf("sealing a test value with hsmgate: %w", err)
	}
	back, err := h.Open(ctx, "_probe", sealedProbe)
	if err != nil {
		return nil, fmt.Errorf("opening a test value with hsmgate: %w", err)
	}
	if back != probe {
		return nil, errors.New("hsmgate gave back another value than the test value that was sealed")
	}
	return h, nil
}

// sealerWait is buildSealer, waited for up to two minutes while hsmgate does not answer (as the program waits for the database); a refusal that hsmgate calls final stops it at once.
func sealerWait(ctx context.Context, warn func(string, ...any)) (seal.Sealer, error) {
	for tries := 0; ; tries++ {
		s, err := buildSealer(ctx)
		if err == nil {
			return s, nil
		}
		if !hsmgate.Transient(err) && !errors.Is(err, seal.ErrUnavailable) || tries >= 24 || ctx.Err() != nil {
			return nil, err
		}
		warn("hsmgate does not answer yet", "error", err.Error())
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(5 * time.Second):
		}
	}
}

const sealKeyUsage = `usage: blobgate seal-key wrap

Puts the key of the stores' secrets (BLOBGATE_SEAL_KEY, or BLOBGATE_SEAL_KEY_FILE) into hsmgate: it seals it with the key BLOBGATE_HSMGATE_KEY of the service
(BLOBGATE_HSMGATE_URL, BLOBGATE_HSMGATE_CA, BLOBGATE_HSMGATE_CERT, BLOBGATE_HSMGATE_KEYFILE) and prints the ciphertext, which is BLOBGATE_SEAL_KEY_SEALED. The ciphertext is opened again, and printed
only if it gives the same key back. The database is not touched and its rows stay as they are: the key is the same text, only where it is kept changes.
Then run the module with BLOBGATE_SEAL_MODE=hsmgate-key, BLOBGATE_SEAL_KEY_SEALED=<the ciphertext> and no BLOBGATE_SEAL_KEY (docs/configuration.md).`

// sealKeyCommand runs `blobgate seal-key ...`; it returns the exit code.
func sealKeyCommand(args []string) int {
	if len(args) != 1 || args[0] != "wrap" {
		fmt.Fprintln(os.Stderr, sealKeyUsage)
		return 2
	}
	plain, err := envfile.Get("BLOBGATE_SEAL_KEY")
	if err != nil {
		fmt.Fprintln(os.Stderr, "seal-key:", err)
		return 2
	}
	if len(plain) < minSealKey {
		fmt.Fprintln(os.Stderr, "seal-key: BLOBGATE_SEAL_KEY (or BLOBGATE_SEAL_KEY_FILE) is not set or is shorter than 16 characters")
		return 2
	}
	c, err := hsmgateClient(0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "seal-key:", err)
		return 2
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ct, err := c.Encrypt(ctx, keyContext(), []byte(plain))
	if err != nil {
		fmt.Fprintln(os.Stderr, "seal-key:", err)
		return 1
	}
	back, err := c.Decrypt(ctx, keyContext(), ct)
	if err != nil || strings.Compare(string(back), plain) != 0 {
		fmt.Fprintln(os.Stderr, "seal-key: the ciphertext did not open to the same key; nothing is printed")
		return 1
	}
	fmt.Println(ct)
	return 0
}
