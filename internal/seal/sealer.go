package seal

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/zystem/blobgate/internal/hsmgate"
)

// Sealer seals and opens the secrets of one store (the column `secret` of storage_stores). The name of the store is bound into what is sealed, so that a value copied to another store's row
// does not open. Where the key is kept differs: Local holds it in the program, Hsmgate keeps it on the token of hsmgate.
type Sealer interface {
	Seal(ctx context.Context, store, plain string) (string, error)
	Open(ctx context.Context, store, sealed string) (string, error)
}

// ErrUnavailable is returned when the service that seals does not answer (hsmgate is down, locked or busy). Waiting can cure it; it is not "the key is wrong".
var ErrUnavailable = errors.New("seal: the sealing service does not answer")

// ErrTooLarge is returned when what is to be sealed is larger than the sealing service takes (hsmgate: `max_bytes` of the key, 8 KiB by default).
var ErrTooLarge = errors.New("seal: the secrets of the store are larger than the sealing service takes")

// Format names how a sealed value was made: FormatLocal (`v3.`, or `v2.` of the first version: a key of the program) or FormatHsmgate (`vault:v<N>:`), "" for anything else.
const (
	FormatLocal   = "local"
	FormatHsmgate = "hsmgate"
)

// FormatOf says by its prefix how a sealed value was made.
func FormatOf(sealed string) string {
	switch {
	case strings.HasPrefix(sealed, tag), strings.HasPrefix(sealed, tagOld):
		return FormatLocal
	case strings.HasPrefix(sealed, "vault:v"):
		return FormatHsmgate
	}
	return ""
}

// Local is the Sealer with a key that the program holds.
type Local struct{ Keys Keys }

// Seal implements Sealer.
func (l Local) Seal(_ context.Context, store, plain string) (string, error) {
	return Seal(l.Keys, store, plain)
}

// Open implements Sealer. A value that hsmgate sealed is not opened here: the error says so.
func (l Local) Open(_ context.Context, store, sealed string) (string, error) {
	if FormatOf(sealed) == FormatHsmgate {
		return "", fmt.Errorf("%w: the secrets of this store were sealed by hsmgate and the program has no hsmgate (BLOBGATE_SEAL_MODE)", ErrOpen)
	}
	return Open(l.Keys, store, sealed)
}

// Hsmgate is the Sealer that has hsmgate seal and open: no key of the secrets is in the program. A row sealed by a key of the program (an earlier format) is opened with Local when it is
// given, so that a program can be moved by `blobgate stores reseal` without a stop; without Local such a row is refused with the words that say why.
type Hsmgate struct {
	Client  *hsmgate.Client
	Context string // the prefix of the context; the name of the store follows it
	Local   *Keys
}

func (h Hsmgate) aad(store string) string { return h.Context + store }

func wrap(err error) error {
	switch {
	case err == nil:
		return nil
	case hsmgate.Transient(err):
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var e *hsmgate.Error
	if errors.As(err, &e) && e.Status == 413 {
		return fmt.Errorf("%w: %v", ErrTooLarge, err)
	}
	return err
}

// Seal implements Sealer.
func (h Hsmgate) Seal(ctx context.Context, store, plain string) (string, error) {
	ct, err := h.Client.Encrypt(ctx, h.aad(store), []byte(plain))
	return ct, wrap(err)
}

// Open implements Sealer.
func (h Hsmgate) Open(ctx context.Context, store, sealed string) (string, error) {
	switch FormatOf(sealed) {
	case FormatLocal:
		if h.Local == nil {
			return "", fmt.Errorf("%w: the secrets of this store are sealed with BLOBGATE_SEAL_KEY and none is set: set it (BLOBGATE_SEAL_MODE=hsmgate-rows keeps reading them) and run `blobgate stores reseal -to hsmgate-rows`", ErrOpen)
		}
		return Open(*h.Local, store, sealed)
	case FormatHsmgate:
		plain, err := h.Client.Decrypt(ctx, h.aad(store), sealed)
		if err != nil {
			if err = wrap(err); !errors.Is(err, ErrUnavailable) {
				err = fmt.Errorf("%w: %v", ErrOpen, err)
			}
			return "", err
		}
		return string(plain), nil
	}
	return "", ErrOpen
}
