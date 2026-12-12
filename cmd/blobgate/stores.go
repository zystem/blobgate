package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/zystem/blobgate/internal/envfile"
	"github.com/zystem/blobgate/internal/hsmgate"
	"github.com/zystem/blobgate/internal/rq"
	"github.com/zystem/blobgate/internal/seal"
)

const storesUsage = `usage: blobgate stores reseal -to hsmgate-rows|local [-dry-run]

Seals the secrets of every store again, where the key is kept: -to hsmgate-rows has hsmgate seal each secret itself (BLOBGATE_SEAL_MODE=hsmgate-rows, no key of the secrets in the program),
-to local seals them with the key of the program (BLOBGATE_SEAL_KEY) again. A row that is in the format asked for is left alone, so the command can be run again. It opens each row, seals it, writes it
only if the row has not changed meanwhile, and opens what it wrote. -dry-run prints what would be done and writes nothing.

It needs the same settings as the program: BLOBGATE_RQLITE_URL; BLOBGATE_HSMGATE_* (docs/hsmgate.md); and the key of the program (BLOBGATE_SEAL_KEY, or BLOBGATE_SEAL_MODE=hsmgate-key with
BLOBGATE_SEAL_KEY_SEALED) for every row that is, or is to be, sealed with it. Run it with every replica already able to read both formats (BLOBGATE_SEAL_MODE=hsmgate-rows with BLOBGATE_SEAL_KEY set),
because a replica that starts afterwards reads the rows in their new format.`

// storesCommand runs `blobgate stores ...`; it returns the exit code.
func storesCommand(args []string) int {
	if len(args) < 1 || args[0] != "reseal" {
		fmt.Fprintln(os.Stderr, storesUsage)
		return 2
	}
	fs := flag.NewFlagSet("stores reseal", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	to := fs.String("to", "", "hsmgate-rows or local")
	dry := fs.Bool("dry-run", false, "print what would be done and write nothing")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, storesUsage) }
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	var target string
	switch *to {
	case sealModeHsmgateRows:
		target = seal.FormatHsmgate
	case sealModeLocal:
		target = seal.FormatLocal
	default:
		fmt.Fprintln(os.Stderr, "stores reseal: -to is hsmgate-rows or local")
		return 2
	}
	url := envfile.Lookup("BLOBGATE_RQLITE_URL")
	if url == "" {
		fmt.Fprintln(os.Stderr, "stores reseal: BLOBGATE_RQLITE_URL is not set")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	keys, err := resealKeys(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "stores reseal:", err)
		return 2
	}
	var client *hsmgate.Client
	if envfile.Lookup("BLOBGATE_HSMGATE_URL") != "" {
		if client, err = hsmgateClient(0); err != nil {
			fmt.Fprintln(os.Stderr, "stores reseal:", err)
			return 2
		}
		defer client.Close()
	}
	return reseal(ctx, rq.New(url), seal.Hsmgate{Client: client, Context: rowContext(), Local: keys}, keys, target, *dry)
}

// resealKeys is the key of the program, when there is one: BLOBGATE_SEAL_KEY (any mode), or the one hsmgate opens in the mode hsmgate-key. In the modes local and hsmgate-key there must be one.
func resealKeys(ctx context.Context) (*seal.Keys, error) {
	if sealMode() == sealModeHsmgateRows {
		plain, err := envfile.Get("BLOBGATE_SEAL_KEY")
		if err != nil || plain == "" {
			return nil, err
		}
		if len(plain) < minSealKey {
			return nil, errors.New("BLOBGATE_SEAL_KEY is shorter than 16 characters")
		}
		k := seal.Key(plain)
		return &k, nil
	}
	text, err := sealKeyText(ctx)
	if err != nil {
		return nil, err
	}
	k := seal.Key(text)
	return &k, nil
}

func reseal(ctx context.Context, db *rq.Client, h seal.Hsmgate, keys *seal.Keys, target string, dry bool) int {
	rows, err := db.Query(ctx, rq.S("SELECT name, secret FROM storage_stores ORDER BY name"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "stores reseal:", err)
		return 1
	}
	changed, same, failed := 0, 0, 0
	for _, r := range rows {
		name, old := rq.Str(r[0]), rq.Str(r[1])
		from := seal.FormatOf(old)
		switch {
		case from == "":
			fmt.Printf("%-32s  unknown format of the sealed secrets\n", name)
			failed++
			continue
		case from == target:
			fmt.Printf("%-32s  %s: already\n", name, target)
			same++
			continue
		case (from == seal.FormatHsmgate || target == seal.FormatHsmgate) && h.Client == nil:
			fmt.Printf("%-32s  %s -> %s: BLOBGATE_HSMGATE_URL is not set\n", name, from, target)
			failed++
			continue
		case (from == seal.FormatLocal || target == seal.FormatLocal) && keys == nil:
			fmt.Printf("%-32s  %s -> %s: the key of the program (BLOBGATE_SEAL_KEY) is not set\n", name, from, target)
			failed++
			continue
		}
		if dry {
			fmt.Printf("%-32s  %s -> %s (dry run: not written)\n", name, from, target)
			changed++
			continue
		}
		if err := resealOne(ctx, db, h, keys, name, old, target); err != nil {
			fmt.Printf("%-32s  %s -> %s: %v\n", name, from, target, err)
			failed++
			continue
		}
		fmt.Printf("%-32s  %s -> %s\n", name, from, target)
		changed++
	}
	verb := "resealed"
	if dry {
		verb = "to reseal"
	}
	fmt.Printf("%d stores: %d %s, %d already in the format, %d failed\n", len(rows), changed, verb, same, failed)
	if failed > 0 {
		return 1
	}
	return 0
}

func resealOne(ctx context.Context, db *rq.Client, h seal.Hsmgate, keys *seal.Keys, name, old, target string) error {
	plain, err := h.Open(ctx, name, old)
	if err != nil {
		return fmt.Errorf("opening: %w", err)
	}
	var sealed string
	if target == seal.FormatHsmgate {
		sealed, err = h.Seal(ctx, name, plain)
	} else {
		sealed, err = seal.Seal(*keys, name, plain)
	}
	if err != nil {
		return fmt.Errorf("sealing: %w", err)
	}
	// what is written is opened again before it is kept, with the same means that will open it
	if back, err := h.Open(ctx, name, sealed); err != nil || back != plain {
		return fmt.Errorf("the new value does not open to the same secrets: nothing written (%v)", err)
	}
	// only if the row is still the one that was opened: a save of the store made meanwhile is not overwritten with its old secrets
	res, err := db.Exec(ctx, false, rq.S("UPDATE storage_stores SET secret = ? WHERE name = ? AND secret = ?", sealed, name, old))
	if err != nil {
		return fmt.Errorf("writing: %w", err)
	}
	if len(res) == 1 && res[0] == 1 {
		return nil
	}
	// rqlite's node that forwards a call to the leader can apply it twice and answer with the second try, which changes no row: read the row before saying that it was changed by someone else
	now, qerr := db.Query(ctx, rq.S("SELECT secret FROM storage_stores WHERE name = ?", name))
	if qerr == nil && len(now) == 1 && rq.Str(now[0][0]) == sealed {
		return nil
	}
	return errors.New("the store was changed while it was resealed: run the command again")
}
