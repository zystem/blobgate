package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zystem/blobgate/internal/backup"
	"github.com/zystem/blobgate/internal/envfile"
)

const backupNodesUsage = `usage: blobgate backup-nodes seal [-file nodes.json]
       blobgate backup-nodes export [-only nodes|key] [-name-nodes NAME] [-name-key NAME] [-namespace NS]

seal: reads the list of the backup nodes (JSON, from the file or the standard input: [{"remote": ":sftp,host=h,user=u:/backups", "secrets": {"pass": "..."}}, ...]) and prints it sealed with
BLOBGATE_BACKUP_KEY. That text is BLOBGATE_BACKUP_NODES_SEALED; the list itself, with the passwords of the nodes, is not kept anywhere in the clear.

export: prints the settings of the backups as Kubernetes Secrets, to keep where the cluster is not: BLOBGATE_BACKUP_NODES_SEALED as the key "nodes" of a first Secret, and BLOBGATE_BACKUP_KEY as the key "key" of a
second one (when hsmgate keeps the key, the ciphertext BLOBGATE_BACKUP_KEY_SEALED as the key "keySealed"), the two documents apart by a line "---" (-only prints one of them). Before it prints, it opens the backup nodes and checks that at least one backup is there. Nothing is written to a file and
nothing is sent: the text goes to the output, so use it as in  blobgate backup-nodes export | kubectl apply -f -  or write it where it is kept (it holds the passwords of the nodes and the key: mode 0600, and
not in the same place as the other).
To use the settings again: a restore needs BLOBGATE_RQLITE_URL, BLOBGATE_BACKUP_NODES_SEALED and BLOBGATE_BACKUP_KEY (or the same names with _FILE) and nothing else (docs/backup.md).`

var k8sName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

type secretMeta struct {
	Name      string `yaml:"name"`
	Namespace string `yaml:"namespace,omitempty"`
}

type secretDoc struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Metadata   secretMeta        `yaml:"metadata"`
	Type       string            `yaml:"type"`
	StringData map[string]string `yaml:"stringData"`
}

func secretYAML(name, ns, key, value string) ([]byte, error) {
	return yaml.Marshal(secretDoc{APIVersion: "v1", Kind: "Secret", Metadata: secretMeta{Name: name, Namespace: ns}, Type: "Opaque", StringData: map[string]string{key: value}})
}

// backupNodesCommand runs `blobgate backup-nodes ...`; it returns the exit code.
func backupNodesCommand(args []string) int {
	if len(args) >= 1 && args[0] == "seal" {
		return backupNodesSeal(args[1:])
	}
	if len(args) < 1 || args[0] != "export" {
		fmt.Fprintln(os.Stderr, backupNodesUsage)
		return 2
	}
	fs := flag.NewFlagSet("backup-nodes export", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	only := fs.String("only", "", "nodes or key: print only that Secret")
	nameNodes := fs.String("name-nodes", "blobgate-backup-nodes", "name of the Secret that holds the nodes")
	nameKey := fs.String("name-key", "blobgate-backup-key", "name of the Secret that holds the key")
	ns := fs.String("namespace", "", "namespace of both Secrets (default: none, kubectl's own)")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, backupNodesUsage) }
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 || (*only != "" && *only != "nodes" && *only != "key") {
		fmt.Fprintln(os.Stderr, backupNodesUsage)
		return 2
	}
	for _, n := range []string{*nameNodes, *nameKey} {
		if !k8sName.MatchString(n) {
			fmt.Fprintf(os.Stderr, "backup-nodes: %q is not a name of a Kubernetes object\n", n)
			return 2
		}
	}
	if *ns != "" && !k8sName.MatchString(*ns) {
		fmt.Fprintf(os.Stderr, "backup-nodes: %q is not a name of a namespace\n", *ns)
		return 2
	}
	nodes, err := envfile.Get("BLOBGATE_BACKUP_NODES_SEALED")
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes:", err)
		return 2
	}
	// the key as it is kept: in the clear, or sealed by hsmgate (BLOBGATE_BACKUP_KEY_SEALED), in which case the Secret holds the ciphertext and is useless without hsmgate
	keyName, keyValue := "key", ""
	if keyValue, err = envfile.Get("BLOBGATE_BACKUP_KEY_SEALED"); err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes:", err)
		return 2
	}
	if keyValue != "" {
		keyName = "keySealed"
	} else if keyValue, err = envfile.Get("BLOBGATE_BACKUP_KEY"); err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes:", err)
		return 2
	}
	key := keyValue
	// the settings are read as the program reads them (the key opened with hsmgate when it is kept there), and the nodes are opened: what is exported has been seen to work
	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer rcancel()
	cfg, err := backupConfig(rctx, envfile.Lookup("BLOBGATE_RQLITE_URL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes:", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ms, err := backup.List(ctx, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes: the backup nodes cannot be read:", err)
		return 1
	}
	if len(ms) == 0 {
		fmt.Fprintln(os.Stderr, "backup-nodes: there is no backup on the nodes: take one (blobgate backup) before the settings are exported")
		return 1
	}
	var out bytes.Buffer
	if *only != "key" {
		d, err := secretYAML(*nameNodes, *ns, "nodes", nodes)
		if err != nil {
			fmt.Fprintln(os.Stderr, "backup-nodes:", err)
			return 1
		}
		out.Write(d)
	}
	if *only != "nodes" {
		d, err := secretYAML(*nameKey, *ns, keyName, key)
		if err != nil {
			fmt.Fprintln(os.Stderr, "backup-nodes:", err)
			return 1
		}
		if out.Len() > 0 {
			out.WriteString("---\n")
		}
		out.Write(d)
	}
	fmt.Fprintf(os.Stderr, "backup-nodes: %d backup(s) found, the newest %s. The text holds secrets: keep it with mode 0600, the key apart from the nodes.\n", len(ms), ms[0].ID)
	_, _ = os.Stdout.Write(out.Bytes())
	return 0
}

// backupNodesSeal runs `blobgate backup-nodes seal`: the list of the nodes in, the sealed text out.
func backupNodesSeal(args []string) int {
	fs := flag.NewFlagSet("backup-nodes seal", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	file := fs.String("file", "", "read the list from this file (default: the standard input)")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, backupNodesUsage) }
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return 2
	}
	kctx, kcancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer kcancel()
	key, err := backupKeyText(kctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes:", err)
		return 2
	}
	in := io.Reader(os.Stdin)
	if *file != "" {
		f, err := os.Open(*file)
		if err != nil {
			fmt.Fprintln(os.Stderr, "backup-nodes:", err)
			return 2
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	list, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes:", err)
		return 2
	}
	sealed, err := backup.SealNodes(key, list)
	if err != nil {
		fmt.Fprintln(os.Stderr, "backup-nodes:", err)
		return 2
	}
	// what is printed is opened again with the same means that will open it
	if back, err := backup.OpenNodes(key, sealed); err != nil || !bytes.Equal(back, list) {
		fmt.Fprintln(os.Stderr, "backup-nodes: the sealed text did not open to the same list; nothing is printed")
		return 1
	}
	fmt.Println(sealed)
	return 0
}
