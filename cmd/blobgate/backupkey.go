package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	hsmgate "github.com/zystem/hsmgate/client"

	"github.com/zystem/blobgate/internal/backup"
	"github.com/zystem/blobgate/internal/envfile"
)

// backupKeyContext is the context hsmgate binds into the sealed key of the backups: the same key of hsmgate as the secrets of the stores use, another context, so that a ciphertext made for one is not
// opened as the other. BLOBGATE_HSMGATE_BACKUP_CONTEXT names another; the policy of hsmgate must allow it (`aad.allow`).
const backupKeyContext = "blobgate/backup-key/v1|"

func backupKeyCtx() string {
	if v := envfile.Lookup("BLOBGATE_HSMGATE_BACKUP_CONTEXT"); v != "" {
		return v
	}
	return backupKeyContext
}

// backupKeyText gives the text the key of the backups is made of: BLOBGATE_BACKUP_KEY, or what hsmgate opens from BLOBGATE_BACKUP_KEY_SEALED. Both set is refused: which key is meant is not for the
// program to guess. Neither set gives "".
func backupKeyText(ctx context.Context) (string, error) {
	plain, err := envfile.Get("BLOBGATE_BACKUP_KEY")
	if err != nil {
		return "", err
	}
	sealed, err := envfile.Get("BLOBGATE_BACKUP_KEY_SEALED")
	if err != nil {
		return "", err
	}
	if sealed == "" {
		return plain, nil
	}
	if plain != "" {
		return "", errors.New("BLOBGATE_BACKUP_KEY and BLOBGATE_BACKUP_KEY_SEALED are both set: the key must not be in the environment in the clear when hsmgate keeps it; remove BLOBGATE_BACKUP_KEY")
	}
	c, err := hsmgateClient(0)
	if err != nil {
		return "", err
	}
	defer c.Close()
	text, err := c.Decrypt(ctx, backupKeyCtx(), sealed)
	if err != nil {
		return "", fmt.Errorf("opening BLOBGATE_BACKUP_KEY_SEALED with hsmgate: %w", err)
	}
	if len(text) < minSealKey {
		return "", errors.New("the key that hsmgate opened is shorter than 16 characters: BLOBGATE_BACKUP_KEY_SEALED is not what `blobgate backup-key wrap` made")
	}
	return string(text), nil
}

// backupConfig reads the settings of the backups; the key is opened with hsmgate when it is kept there.
func backupConfig(ctx context.Context, rqliteURL string) (backup.Config, error) {
	key, err := backupKeyText(ctx)
	if err != nil {
		return backup.Config{}, err
	}
	return backup.FromEnvWithKey(rqliteURL, key)
}

// backupConfigWait is backupConfig, waited for up to two minutes while hsmgate does not answer (as the start waits for the database); a refusal that hsmgate calls final stops it at once.
func backupConfigWait(ctx context.Context, rqliteURL string, warn func(string, ...any)) (backup.Config, error) {
	for tries := 0; ; tries++ {
		cfg, err := backupConfig(ctx, rqliteURL)
		if err == nil {
			return cfg, nil
		}
		if !hsmgate.Transient(err) || tries >= 24 || ctx.Err() != nil {
			return backup.Config{}, err
		}
		warn("hsmgate does not answer yet (the key of the backups)", "error", err.Error())
		select {
		case <-ctx.Done():
			return backup.Config{}, err
		case <-time.After(5 * time.Second):
		}
	}
}

const backupKeyUsage = `usage: blobgate backup-key wrap

Puts the key of the backups (BLOBGATE_BACKUP_KEY, or BLOBGATE_BACKUP_KEY_FILE) into hsmgate: it seals it with the key BLOBGATE_HSMGATE_KEY of the service (BLOBGATE_HSMGATE_URL, BLOBGATE_HSMGATE_CA,
BLOBGATE_HSMGATE_CERT, BLOBGATE_HSMGATE_KEYFILE) with the context BLOBGATE_HSMGATE_BACKUP_CONTEXT (blobgate/backup-key/v1|) and prints the ciphertext, which is BLOBGATE_BACKUP_KEY_SEALED. It is opened
again, and printed only if it gives the same key back. The backups on the nodes and the sealed list of the nodes stay as they are: the key is the same text, only where it is kept changes.
Then give the program BLOBGATE_BACKUP_KEY_SEALED and no BLOBGATE_BACKUP_KEY (docs/backup.md).`

// backupKeyCommand runs `blobgate backup-key ...`; it returns the exit code.
func backupKeyCommand(args []string) int {
	if len(args) != 1 || args[0] != "wrap" {
		fmt.Fprintln(os.Stderr, backupKeyUsage)
		return 2
	}
	plain, err := envfile.Get("BLOBGATE_BACKUP_KEY")
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-key:", err)
		return 2
	}
	if len(plain) < minSealKey {
		fmt.Fprintln(os.Stderr, "backup-key: BLOBGATE_BACKUP_KEY (or BLOBGATE_BACKUP_KEY_FILE) is not set or is shorter than 16 characters")
		return 2
	}
	c, err := hsmgateClient(0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-key:", err)
		return 2
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ct, err := c.Encrypt(ctx, backupKeyCtx(), []byte(plain))
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-key:", err)
		return 1
	}
	back, err := c.Decrypt(ctx, backupKeyCtx(), ct)
	if err != nil || strings.Compare(string(back), plain) != 0 {
		fmt.Fprintln(os.Stderr, "backup-key: the ciphertext did not open to the same key; nothing is printed")
		return 1
	}
	fmt.Println(ct)
	return 0
}
