package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/rclone/rclone/fs"
)

// Versioning is what the bucket of an S3 node says about versioning: "Unversioned", "Enabled" or "Suspended". It is rclone's own `versioning` command of the S3 backend, which only reads when it
// is given no argument. A node of another kind, a server that does not answer the question and a credential that may not ask it give an error.
func (n *Node) Versioning(ctx context.Context) (string, error) {
	c, ok := n.F.(fs.Commander)
	if !ok {
		return "", fs.ErrorCommandNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := c.Command(ctx, "versioning", nil, nil)
	if err != nil {
		return "", err
	}
	// the S3 backend answers with the type of the SDK (a string underneath), not with a string
	if v := reflect.ValueOf(out); v.IsValid() && v.Kind() == reflect.String {
		return v.String(), nil
	}
	return "", fmt.Errorf("an answer of another kind: %T", out)
}

// versioningCheck asks the bucket of every S3 node whether versioning is on. A bucket that keeps every removed object as an old version never gives its room back, and nothing else says so: the
// round trip of Check passes. It returns what refuses the node ("" if none) and what only warns.
func (m *Mirror) versioningCheck(ctx context.Context) (bad string, warnings []string) {
	for _, n := range m.Nodes {
		if n.Spec.Backend != "s3" {
			continue
		}
		st, err := n.Versioning(ctx)
		switch {
		case err != nil && errors.Is(err, fs.ErrorCommandNotFound):
			continue
		case err != nil:
			warnings = append(warnings, fmt.Sprintf("node %s: whether the bucket has versioning on could not be read (%v); if it has, what the store removes stays there as old versions and no room is freed", n.ID, err))
		case st == "Enabled":
			return fmt.Sprintf("node %s: the bucket has versioning on: what the store removes would stay there as old versions and no room would ever be freed; switch versioning off (a suspended one is accepted)", n.ID), warnings
		case st == "Suspended":
			warnings = append(warnings, fmt.Sprintf("node %s: versioning of the bucket is suspended: new removals free their room, but the old versions that were kept while it was on are still there and use room", n.ID))
		}
	}
	return "", warnings
}
