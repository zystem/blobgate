package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// A bucket with versioning on keeps every removed object as an old version, so no room is ever freed: registration and `:check` refuse it before they write anything; a suspended one is
// accepted with a warning, and an unversioned one with none. (Found on Ceph RGW, 2026-12-04, where both used to answer ok.) Runs on Ceph (startCeph) or MinIO, as the environment gives.
func TestRealVersionedBucketIsRefused(t *testing.T) {
	m, _ := startCeph(t)
	r := newRig(t, nil)
	ctx := context.Background()
	// a suspended bucket keeps a delete marker of what the check removed: the bucket is emptied version by version before it is removed (cleanups run last in, first out)
	t.Cleanup(func() {
		vo, err := m.client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(m.bucket)})
		if err != nil {
			t.Errorf("list versions: %v", err)
			return
		}
		for _, v := range vo.Versions {
			_, _ = m.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(m.bucket), Key: v.Key, VersionId: v.VersionId})
		}
		for _, v := range vo.DeleteMarkers {
			_, _ = m.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(m.bucket), Key: v.Key, VersionId: v.VersionId})
		}
	})
	setVersioning := func(status types.BucketVersioningStatus) {
		t.Helper()
		if _, err := m.client.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: aws.String(m.bucket),
			VersioningConfiguration: &types.VersioningConfiguration{Status: status}}); err != nil {
			t.Fatalf("set versioning %s: %v", status, err)
		}
	}
	answer := func(d []byte) (msg string, warnings []string) {
		var a struct {
			Detail   string   `json:"detail"`
			Warnings []string `json:"warnings"`
		}
		if err := json.Unmarshal(d, &a); err != nil {
			t.Fatalf("not JSON: %s", d)
		}
		return a.Detail + string(d), a.Warnings
	}

	// versioning on: the store is not registered, and nothing was written to the bucket
	setVersioning(types.BucketVersioningStatusEnabled)
	code, d := r.admin("PUT", "/v1/admin/stores/vb", m.store(nil))
	if msg, _ := answer(d); code != 400 || !strings.Contains(msg, "versioning on") {
		t.Fatalf("a versioned bucket was registered or refused for another reason: %d %s", code, d)
	}
	if n := len(m.objects()); n != 0 {
		t.Fatalf("the refused check left %d objects", n)
	}
	vo, err := m.client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(m.bucket)})
	if err != nil || len(vo.Versions)+len(vo.DeleteMarkers) != 0 {
		t.Fatalf("the refused check left versions or markers: %v %+v", err, vo)
	}

	// suspended: accepted, with the warning
	setVersioning(types.BucketVersioningStatusSuspended)
	code, d = r.admin("PUT", "/v1/admin/stores/vb", m.store(nil))
	if _, w := answer(d); code != 200 || len(w) != 1 || !strings.Contains(w[0], "suspended") {
		t.Fatalf("suspended: %d %s", code, d)
	}
	code, d = r.admin("POST", "/v1/admin/stores/vb:check", nil)
	if _, w := answer(d); code != 200 || len(w) != 1 || !strings.Contains(w[0], "suspended") {
		t.Fatalf(":check of a suspended one: %d %s", code, d)
	}

	// turned on after the registration: :check refuses
	setVersioning(types.BucketVersioningStatusEnabled)
	code, d = r.admin("POST", "/v1/admin/stores/vb:check", nil)
	if msg, _ := answer(d); code != 502 || !strings.Contains(msg, "versioning on") {
		t.Fatalf(":check of a versioned one: %d %s", code, d)
	}
	setVersioning(types.BucketVersioningStatusSuspended) // the bucket must be left as it can be removed
}
