package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/rclone/rclone/fs"
)

// answering is a local node that says it is an S3 one and answers the question about versioning the way rclone's S3 backend does.
type answering struct {
	fs.Fs
	state any // a string, or a type with a string underneath, as the SDK's is
	err   error
}

func (a *answering) Command(_ context.Context, name string, _ []string, _ map[string]string) (any, error) {
	if name != "versioning" {
		return nil, fs.ErrorCommandNotFound
	}
	return a.state, a.err
}

// status is a type of its own with a string underneath, like the SDK's BucketVersioningStatus, which is what rclone's backend returns.
type status string

func versioningMirror(t *testing.T, backend string, f fs.Fs) *Mirror {
	t.Helper()
	spec := NodeSpec{Backend: backend, Path: t.TempDir()}
	local, err := NodeSpec{Backend: "local", Path: spec.Path}.Open(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if f == nil {
		f = local
	} else {
		f.(*answering).Fs = local
	}
	n := NewNode(spec, f)
	n.ID = "n1"
	return &Mirror{Name: "v", Nodes: []*Node{n}, MinAcks: 1}
}

func TestCheckVersioning(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name, backend, state string
		err                  error
		refused              bool
		warn                 string
	}{
		{"unversioned", "s3", "Unversioned", nil, false, ""},
		{"enabled", "s3", "Enabled", nil, true, "versioning on"},
		{"suspended", "s3", "Suspended", nil, false, "suspended"},
		{"the server does not say", "s3", "", errors.New("501 not implemented"), false, "could not be read"},
		{"a backend without the question", "s3", "", fs.ErrorCommandNotFound, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := versioningMirror(t, c.backend, &answering{state: status(c.state), err: c.err})
			bad, warnings := m.Check(ctx)
			switch {
			case c.refused && !strings.Contains(bad, c.warn):
				t.Fatalf("not refused as expected: %q", bad)
			case !c.refused && bad != "":
				t.Fatalf("refused: %q", bad)
			case !c.refused && c.warn != "" && (len(warnings) != 1 || !strings.Contains(warnings[0], c.warn)):
				t.Fatalf("warnings: %v", warnings)
			case !c.refused && c.warn == "" && len(warnings) != 0:
				t.Fatalf("warned: %v", warnings)
			}
		})
	}
	// a node that is not S3 is not asked, even if it could answer
	m := versioningMirror(t, "local", &answering{state: status("Enabled")})
	if bad, warnings := m.Check(ctx); bad != "" || len(warnings) != 0 {
		t.Fatalf("a local node was refused or warned about: %q %v", bad, warnings)
	}
	// a plain local node
	if bad, warnings := versioningMirror(t, "local", nil).Check(ctx); bad != "" || len(warnings) != 0 {
		t.Fatalf("%q %v", bad, warnings)
	}
}
