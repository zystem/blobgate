package store

import (
	"bytes"
	"errors"
	"testing"
)

func TestCipher(t *testing.T) {
	c, err := NewCipher(2, map[string]string{"1": "the-first-key-of-the-test", "2": "the-second-key-of-the-test"})
	if err != nil {
		t.Fatal(err)
	}
	plain := bytes.Repeat([]byte("data"), 1000)
	sealed, err := c.Seal("001/a/b", "gen1", 3, plain)
	if err != nil || len(sealed) != len(plain)+EncOverhead || bytes.Contains(sealed, []byte("datadata")) {
		t.Fatalf("%v %d", err, len(sealed))
	}
	if got, err := c.Open("001/a/b", "gen1", 3, sealed); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("open: %v", err)
	}
	// a block moved to another place, number, generation or object does not open there
	for _, where := range []struct {
		full, gen string
		n         int
	}{{"001/a/c", "gen1", 3}, {"001/a/b", "gen2", 3}, {"001/a/b", "gen1", 4}} {
		if _, err := c.Open(where.full, where.gen, where.n, sealed); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%v opened in another place: %v", where, err)
		}
	}
	// a changed byte
	bad := append([]byte(nil), sealed...)
	bad[len(bad)-1] ^= 1
	if _, err := c.Open("001/a/b", "gen1", 3, bad); !errors.Is(err, ErrDecrypt) {
		t.Fatal("a changed block opened")
	}
	// the key by its id: one that was dropped, and another text under the same id
	old, _ := NewCipher(1, map[string]string{"1": "the-first-key-of-the-test"})
	s1, _ := old.Seal("k", "g", 0, plain)
	only2, _ := NewCipher(2, map[string]string{"2": "the-second-key-of-the-test"})
	var nk *ErrNoKey
	if _, err := only2.Open("k", "g", 0, s1); !errors.As(err, &nk) || nk.ID != 1 {
		t.Fatalf("a dropped key: %v", err)
	}
	other, _ := NewCipher(1, map[string]string{"1": "another-text-under-the-same-id"})
	if _, err := other.Open("k", "g", 0, s1); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("a wrong key: %v", err)
	}
	// the current key must be one of the keys; ids are numbers from 1
	if _, err := NewCipher(3, map[string]string{"1": "x"}); err == nil {
		t.Fatal("a current key that is not there")
	}
	if _, err := NewCipher(0, map[string]string{"0": "x"}); err == nil {
		t.Fatal("key 0")
	}
	// two sealings of one block differ (a fresh nonce)
	a, _ := c.Seal("k", "g", 0, plain)
	b, _ := c.Seal("k", "g", 0, plain)
	if bytes.Equal(a, b) {
		t.Fatal("the nonce is not fresh")
	}
}

func FuzzOpen(f *testing.F) {
	c, _ := NewCipher(1, map[string]string{"1": "the-first-key-of-the-test"})
	s, _ := c.Seal("k", "g", 0, []byte("x"))
	f.Add(s)
	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := c.Open("k", "g", 0, data)
		if err == nil {
			// whatever opens is what Seal makes: sealed again for the same place it opens to the same bytes, and in another place it does not open
			again, serr := c.Seal("k", "g", 0, got)
			if serr != nil {
				t.Fatal(serr)
			}
			if back, oerr := c.Open("k", "g", 0, again); oerr != nil || string(back) != string(got) {
				t.Fatalf("sealed again: %v", oerr)
			}
			if _, oerr := c.Open("k", "g", 1, data); oerr == nil {
				t.Fatal("a block opened in the place of another block")
			}
		}
	})
}

// A block that Seal made opens to what was sealed, and a changed byte anywhere is refused.
func FuzzSealOpenRoundTrip(f *testing.F) {
	c, _ := NewCipher(1, map[string]string{"1": "the-first-key-of-the-test"})
	f.Add([]byte("hello"), 3)
	f.Add([]byte{}, 0)
	f.Fuzz(func(t *testing.T, plain []byte, flip int) {
		s, err := c.Seal("k", "g", 0, plain)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Open("k", "g", 0, s)
		if err != nil || string(got) != string(plain) {
			t.Fatalf("round trip: %v", err)
		}
		if len(s) == 0 {
			return
		}
		if flip < 0 {
			flip = -(flip + 1)
		}
		bad := append([]byte(nil), s...)
		bad[flip%len(bad)] ^= 0x01
		if _, err := c.Open("k", "g", 0, bad); err == nil {
			t.Fatalf("a changed byte %d of %d was not refused", flip%len(bad), len(bad))
		}
	})
}

// Two spellings of one number that an older version of the module saved: one key if the texts are the same, an error if they are not, and the same at every start.
func TestKeyIdAliasesAreDeterministic(t *testing.T) {
	if _, err := NewCipher(1, map[string]string{"1": "the text of the key", "01": "the text of the key"}); err != nil {
		t.Fatalf("one text under two spellings: %v", err)
	}
	for i := 0; i < 50; i++ {
		if _, err := NewCipher(1, map[string]string{"1": "the text of the key", "01": "another text for the key"}); err == nil {
			t.Fatal("two texts for one id were accepted: which one is the key is left to the order of a map")
		}
	}
}
