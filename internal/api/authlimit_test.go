package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// An address that keeps presenting a wrong credential is refused, with the right one too, until the minute is over; calls that present none are not counted.
func TestFailedCallsAreLimited(t *testing.T) {
	now := time.Now()
	var shift time.Duration
	r := newRig(t, func(c *Config) { c.AuthFailures = 5; c.Now = func() time.Time { return now.Add(shift) } })
	r.mirror(0)
	admin := func(token string) (int, http.Header) {
		h := map[string]string{}
		if token != "" {
			h["Authorization"] = "Bearer " + token
		}
		code, _, hdr := r.do("GET", "/v1/admin/stores", h, nil)
		return code, hdr
	}
	for range 20 {
		if code, _ := admin(""); code != 401 {
			t.Fatalf("a call with no token: %d", code)
		}
	}
	for i := range 5 {
		if code, _ := admin("a-wrong-token-of-enough-length"); code != 401 {
			t.Fatalf("failure %d: %d", i+1, code)
		}
	}
	code, hdr := admin(adminT)
	if secs, _ := strconv.Atoi(hdr.Get("Retry-After")); code != 429 || secs < 1 || secs > 60 {
		t.Fatalf("the right token after 5 failures: %d, Retry-After %q", code, hdr.Get("Retry-After"))
	}
	// every door of the address is shut: the core and the S3 door too
	if code, _, _ := r.core("GET", "/v1/stores", "", nil, nil); code != 429 {
		t.Fatalf("the core: %d", code)
	}
	if _, err := r.s3ClientTries("001", secret1, 1).ListBuckets(context.Background(), &s3.ListBucketsInput{}); err == nil {
		t.Fatal("the S3 door answered")
	}
	shift = 61 * time.Second
	if code, _ := admin(adminT); code != 200 {
		t.Fatalf("after the minute: %d", code)
	}
}

// A wrong signature at the S3 door and a wrong token of the core are counted like a wrong admin token.
func TestFailedSignaturesAndTokensAreCounted(t *testing.T) {
	r := newRig(t, func(c *Config) { c.AuthFailures = 4 })
	r.mirror(0)
	bad := r.s3ClientTries("001", "not-the-secret-of-this-tenant-at-all", 1)
	for range 2 {
		if _, err := bad.ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String("main")}); err == nil {
			t.Fatal("a wrong secret was taken")
		}
		if code, _, _ := r.do("GET", "/v1/stores", map[string]string{"Authorization": "Bearer wrong", "X-Blobgate-Tenant": "001"}, nil); code != 401 {
			t.Fatalf("a wrong token: %d", code)
		}
	}
	if code, _, _ := r.core("GET", "/v1/stores", "", nil, nil); code != 429 {
		t.Fatalf("after four failures: %d", code)
	}
}

// With no limit set nothing is refused, however often a call fails.
func TestNoLimitOfFailures(t *testing.T) {
	r := newRig(t, nil)
	for range 100 {
		if code, _, _ := r.do("GET", "/v1/admin/stores", map[string]string{"Authorization": "Bearer wrong"}, nil); code != 401 {
			t.Fatalf("%d", code)
		}
	}
}

// Failures are counted by the address of the connection (an IPv6 address by its /64), and the memory of the counts is bounded.
func TestCountsAreByAddressAndBounded(t *testing.T) {
	who := func(addr string) string {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = addr
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		return callerOf(req)
	}
	if who("192.0.2.1:5000") != "192.0.2.1" || who("[2001:db8:1:2:3::4]:80") != who("[2001:db8:1:2:ffff::1]:81") || who("[2001:db8:1:3::1]:80") == who("[2001:db8:1:2::1]:80") {
		t.Fatal(who("192.0.2.1:5000"), who("[2001:db8:1:2:3::4]:80"))
	}
	l := authLimiter{max: 2, m: map[string]authCount{}}
	now := time.Now()
	for i := range 3 * authAddresses {
		l.fail(strconv.Itoa(i), now)
	}
	if len(l.m) > authAddresses {
		t.Fatalf("%d addresses are kept", len(l.m))
	}
	l.fail("a", now)
	if l.wait("a", now) != 0 || !l.fail("a", now) || l.wait("a", now) != time.Minute || l.wait("b", now) != 0 || l.wait("a", now.Add(time.Minute)) != 0 {
		t.Fatal("the count of one address")
	}
}
