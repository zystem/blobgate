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
)

// Where the key that seals the secrets of the stores in the database comes from (BLOBGATE_SEAL_MODE, docs/configuration.md).
const (
	sealModeLocal      = "local"       // the text of the key is BLOBGATE_SEAL_KEY
	sealModeHsmgateKey = "hsmgate-key" // the text of the key is in hsmgate: BLOBGATE_SEAL_KEY_SEALED is what hsmgate gave when the key was put there, and it opens it at the start
)

// sealKeyContext is the context hsmgate binds into the sealed key: a key that hsmgate lets this client open only with a context that begins with it (`aad.allow` there). The operator may name
// another with BLOBGATE_HSMGATE_CONTEXT; a ciphertext made with one context is opened only with the same one.
const sealKeyContext = "blobgate/seal-key/v1|"

const minSealKey = 16

// hsmgateClient makes the client of hsmgate from the settings, and says which context the sealed key uses.
func hsmgateClient() (*hsmgate.Client, string, error) {
	c, err := hsmgate.New(hsmgate.Config{
		URL:      envfile.Lookup("BLOBGATE_HSMGATE_URL"),
		Key:      envfile.Lookup("BLOBGATE_HSMGATE_KEY"),
		CAFile:   envfile.Lookup("BLOBGATE_HSMGATE_CA"),
		CertFile: envfile.Lookup("BLOBGATE_HSMGATE_CERT"),
		KeyFile:  envfile.Lookup("BLOBGATE_HSMGATE_KEYFILE"),
	})
	if err != nil {
		return nil, "", err
	}
	aad := sealKeyContext
	if v := envfile.Lookup("BLOBGATE_HSMGATE_CONTEXT"); v != "" {
		aad = v
	}
	return c, aad, nil
}

// sealKeyText gives the text the key of the stores' secrets is made of, by the mode. It refuses settings that contradict each other rather than choose one: which of two keys is meant is not for
// the program to guess.
func sealKeyText(ctx context.Context) (string, error) {
	mode := envfile.Lookup("BLOBGATE_SEAL_MODE")
	if mode == "" {
		mode = sealModeLocal
	}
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
		c, aad, err := hsmgateClient()
		if err != nil {
			return "", err
		}
		defer c.Close()
		text, err := c.Decrypt(ctx, aad, sealed)
		if err != nil {
			return "", fmt.Errorf("opening BLOBGATE_SEAL_KEY_SEALED with hsmgate: %w", err)
		}
		if len(text) < minSealKey {
			return "", errors.New("the key that hsmgate opened is shorter than 16 characters: BLOBGATE_SEAL_KEY_SEALED is not what `blobgate seal-key wrap` made")
		}
		return string(text), nil
	default:
		return "", fmt.Errorf("BLOBGATE_SEAL_MODE is %q: local or hsmgate-key", mode)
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
	c, aad, err := hsmgateClient()
	if err != nil {
		fmt.Fprintln(os.Stderr, "seal-key:", err)
		return 2
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ct, err := c.Encrypt(ctx, aad, []byte(plain))
	if err != nil {
		fmt.Fprintln(os.Stderr, "seal-key:", err)
		return 1
	}
	back, err := c.Decrypt(ctx, aad, ct)
	if err != nil || strings.Compare(string(back), plain) != 0 {
		fmt.Fprintln(os.Stderr, "seal-key: the ciphertext did not open to the same key; nothing is printed")
		return 1
	}
	fmt.Println(ct)
	return 0
}
