package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/zystem/blobgate/internal/envfile"
	"github.com/zystem/blobgate/internal/store"
)

type nodeEnv struct {
	Remote  string            `json:"remote"`
	Backend string            `json:"backend"`
	Options map[string]string `json:"options"`
	Path    string            `json:"path"`
	Secrets map[string]string `json:"secrets"`
}

// sealedPrefix begins a list of nodes that is sealed with the key of the backups.
const sealedPrefix = "bbn1."

func nodesAEAD(key string) (cipher.AEAD, error) {
	k := sha256.Sum256([]byte("blobgate/backup-nodes/v1|" + key))
	b, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// SealNodes seals a JSON list of backup nodes (the passwords of the nodes are in it) with the key of the backups. The key is another one than the key of the blocks, made from the same text.
func SealNodes(key string, list []byte) (string, error) {
	if len(key) < 16 {
		return "", errors.New("BLOBGATE_BACKUP_KEY is not set or is shorter than 16 characters")
	}
	if _, _, err := ParseNodes(list); err != nil {
		return "", err
	}
	ad, err := nodesAEAD(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, ad.NonceSize())
	_, _ = rand.Read(nonce)
	return sealedPrefix + base64.RawURLEncoding.EncodeToString(ad.Seal(nonce, nonce, list, []byte("nodes"))), nil
}

// OpenNodes opens what SealNodes made.
func OpenNodes(key, sealed string) ([]byte, error) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(sealed), sealedPrefix)
	if !ok {
		return nil, errors.New("BLOBGATE_BACKUP_NODES_SEALED is not what `blobgate backup-nodes seal` prints")
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	ad, aerr := nodesAEAD(key)
	if err != nil || aerr != nil || len(data) < ad.NonceSize()+ad.Overhead() {
		return nil, errors.New("BLOBGATE_BACKUP_NODES_SEALED is not what `blobgate backup-nodes seal` prints")
	}
	plain, err := ad.Open(nil, data[:ad.NonceSize()], data[ad.NonceSize():], []byte("nodes"))
	if err != nil {
		return nil, errors.New("BLOBGATE_BACKUP_NODES_SEALED does not open: BLOBGATE_BACKUP_KEY is not the key it was sealed with")
	}
	return plain, nil
}

// ParseNodes reads a JSON list of nodes: [{"remote": ":sftp,host=h,user=u:/backups", "secrets": {"pass": "..."}}, ...] (the same node as in a store).
func ParseNodes(list []byte) ([]store.NodeSpec, store.Secrets, error) {
	var nodes []nodeEnv
	var secrets store.Secrets
	if err := json.Unmarshal(list, &nodes); err != nil {
		return nil, secrets, fmt.Errorf("the backup nodes are not a JSON list of nodes: %w", err)
	}
	var specs []store.NodeSpec
	for _, n := range nodes {
		spec := store.NodeSpec{Backend: n.Backend, Options: n.Options, Path: n.Path}
		if n.Remote != "" {
			var err error
			if spec, err = store.ParseRemote(n.Remote); err != nil {
				return nil, secrets, err
			}
			for k, v := range n.Options {
				spec.Options[k] = v
			}
		}
		specs = append(specs, spec)
		secrets.Nodes = append(secrets.Nodes, n.Secrets)
	}
	return specs, secrets, nil
}

// Configured says whether the environment names backup nodes at all.
func Configured() bool {
	for _, name := range []string{"BLOBGATE_BACKUP_NODES_SEALED", "BLOBGATE_BACKUP_NODES"} {
		if v, err := envfile.Get(name); err != nil || v != "" {
			return true
		}
	}
	return false
}

// FromEnv reads the settings of the backups from the environment:
//
//	BLOBGATE_BACKUP_NODES_SEALED  the list of nodes, sealed with the key of the backups (`blobgate backup-nodes seal`)
//	BLOBGATE_BACKUP_KEY           the text the sealing key is made of (at least 16 characters; keep it apart from the database and from the nodes)
//	BLOBGATE_BACKUP_KEEP          how many backups are kept (7)
//	BLOBGATE_BACKUP_MIN_ACKS      nodes that must take every block (0: all)
func FromEnv(rqliteURL string) (Config, error) {
	key, err := envfile.Get("BLOBGATE_BACKUP_KEY")
	if err != nil {
		return Config{}, err
	}
	return FromEnvWithKey(rqliteURL, key)
}

// FromEnvWithKey is FromEnv with the key given by the caller (the program may open it with hsmgate first: BLOBGATE_BACKUP_KEY_SEALED).
func FromEnvWithKey(rqliteURL, key string) (Config, error) {
	if v, err := envfile.Get("BLOBGATE_BACKUP_NODES"); err != nil || v != "" {
		if err != nil {
			return Config{}, err
		}
		return Config{}, errors.New("BLOBGATE_BACKUP_NODES is not read any more: the passwords of the nodes must not sit in the clear. Seal the list: `blobgate backup-nodes seal < nodes.json`, and set BLOBGATE_BACKUP_NODES_SEALED")
	}
	raw, err := envfile.Get("BLOBGATE_BACKUP_NODES_SEALED")
	if err != nil {
		return Config{}, err
	}
	if raw == "" {
		return Config{}, errors.New("BLOBGATE_BACKUP_NODES_SEALED is not set")
	}
	if len(key) < 16 {
		return Config{}, errors.New("BLOBGATE_BACKUP_KEY (or BLOBGATE_BACKUP_KEY_SEALED) is not set or the key is shorter than 16 characters")
	}
	list, err := OpenNodes(key, raw)
	if err != nil {
		return Config{}, err
	}
	specs, secrets, err := ParseNodes(list)
	if err != nil {
		return Config{}, err
	}
	c := Config{RqliteURL: rqliteURL, Key: key, Nodes: specs, Secrets: secrets}
	for name, dst := range map[string]*int{"BLOBGATE_BACKUP_KEEP": &c.Keep, "BLOBGATE_BACKUP_MIN_ACKS": &c.MinAcks} {
		if v := envfile.Lookup(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				return Config{}, fmt.Errorf("%s is not a number", name)
			}
			*dst = n
		}
	}
	return c, nil
}
