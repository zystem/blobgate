package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/zystem/blobgate/internal/layout"
	"github.com/zystem/blobgate/internal/store"
)

// The fuzz targets of the parsers of what a client sends. Each calls the function the server calls and checks what the answer must satisfy, not only that nothing panics.
// A crash that go test -fuzz finds is kept in testdata/fuzz/<target>/ and replayed by every `go test`.

func FuzzParseRange(f *testing.F) {
	for _, s := range []string{"bytes=0-0", "bytes=5-", "bytes=-3", "bytes=1-2,4-5", "bytes=9223372036854775807-", "bytes=--1", "bytes=-0", "bytes= 1-2", "bytes=007-8", "", "bytes=1-0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, h string) {
		a, b, ok := parseRange(h)
		if a2, b2, ok2 := parseRange(h); a2 != a || b2 != b || ok2 != ok {
			t.Fatalf("not deterministic for %q", h)
		}
		if !ok {
			return
		}
		switch {
		case a == -1: // the last b bytes
			if b < 1 {
				t.Fatalf("%q: suffix of %d bytes", h, b)
			}
		case b == -1: // from a to the end
			if a < 0 {
				t.Fatalf("%q: starts at %d", h, a)
			}
		default:
			if a < 0 || b < a {
				t.Fatalf("%q: range %d-%d", h, a, b)
			}
		}
		// what the program writes for the range is read back as the same range
		var again string
		switch {
		case a == -1:
			again = "bytes=-" + strconv.FormatInt(b, 10)
		case b == -1:
			again = "bytes=" + strconv.FormatInt(a, 10) + "-"
		default:
			again = "bytes=" + strconv.FormatInt(a, 10) + "-" + strconv.FormatInt(b, 10)
		}
		if a3, b3, ok3 := parseRange(again); !ok3 || a3 != a || b3 != b {
			t.Fatalf("%q read as %d-%d, written %q, read as %d-%d %v", h, a, b, again, a3, b3, ok3)
		}
	})
}

func FuzzParseCopySource(f *testing.F) {
	for _, s := range []string{"/b/k", "b/k", "/b/a%2Fb", "/b/k?versionId=1", "/b/", "//k", "/b/%00", "/b/..%2Fx", "%", "/b/a/../b", "%25/0"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		r := httptest.NewRequest(http.MethodPut, "/x", nil)
		r.Header["X-Amz-Copy-Source"] = []string{src}
		w := httptest.NewRecorder()
		bucket, key, ok := parseCopySource(w, r)
		if !ok {
			if w.Code < 400 {
				t.Fatalf("%q refused with %d", src, w.Code)
			}
			return
		}
		if bucket == "" || strings.Contains(bucket, "/") || layout.Valid(key) != "" {
			t.Fatalf("%q gave bucket %q key %q", src, bucket, key)
		}
		// the form the clients write (the whole path is URL-encoded, the bucket too: "%25/0" is the bucket "%") is read back as the same pair
		r.Header["X-Amz-Copy-Source"] = []string{"/" + url.PathEscape(bucket) + "/" + url.PathEscape(key)}
		b2, k2, ok2 := parseCopySource(httptest.NewRecorder(), r)
		if !ok2 || b2 != bucket || k2 != key {
			t.Fatalf("%q: %q %q, written back %q %q %v", src, bucket, key, b2, k2, ok2)
		}
	})
}

func FuzzReadMeta(f *testing.F) {
	f.Add("text/plain", "color", "red")
	f.Add("", "a b", "x")
	f.Add("a\r\nb", "k", "v")
	f.Add("x", strings.Repeat("k", 65), "v")
	f.Add("x", "k_1-2", "v\x01")
	f.Fuzz(func(t *testing.T, ctype, name, value string) {
		r := httptest.NewRequest(http.MethodPut, "/x", nil)
		r.Header["Content-Type"] = []string{ctype}
		r.Header[metaHeader+name] = []string{value}
		om, e := readMeta(r)
		if e != nil {
			if e.code != 400 {
				t.Fatalf("status %d", e.code)
			}
			return
		}
		if len(om.ContentType) > 255 || strings.ContainsAny(om.ContentType, "\r\n") {
			t.Fatalf("content type %q", om.ContentType)
		}
		total := 0
		for k, v := range om.Pairs {
			if len(k) < 1 || len(k) > 64 || len(v) > 1024 || k != strings.ToLower(k) {
				t.Fatalf("pair %q=%q", k, v)
			}
			for i := 0; i < len(k); i++ {
				c := k[i]
				if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
					t.Fatalf("name %q", k)
				}
			}
			for i := 0; i < len(v); i++ {
				if v[i] < ' ' || v[i] == 0x7f {
					t.Fatalf("value %q", v)
				}
			}
			total += len(k) + len(v)
		}
		if len(om.Pairs) > maxMetaKeys || total > maxMetaSize {
			t.Fatalf("%d pairs, %d bytes", len(om.Pairs), total)
		}
	})
}

func FuzzCompleteBody(f *testing.F) {
	f.Add([]byte(`<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>"abc"</ETag></Part></CompleteMultipartUpload>`))
	f.Add([]byte(`<CompleteMultipartUpload></CompleteMultipartUpload>`))
	f.Add([]byte(`<a><Part><PartNumber>x</PartNumber></Part></a>`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		parts, ok := parseCompleteBody(raw)
		if !ok {
			if parts != nil {
				t.Fatal("parts with a refusal")
			}
			return
		}
		if len(parts) == 0 {
			t.Fatal("no part and no refusal")
		}
		for _, p := range parts {
			if len(p) != 2 {
				t.Fatalf("a part of %d fields", len(p))
			}
			if e, _ := p[1].(string); strings.HasPrefix(e, `"`) || strings.HasSuffix(e, `"`) {
				t.Fatalf("quotes left on %q", e)
			}
		}
		// the native call takes it as JSON
		if _, err := json.Marshal(map[string]any{"parts": parts}); err != nil {
			t.Fatal(err)
		}
	})
}

func FuzzDeleteBody(f *testing.F) {
	f.Add([]byte(`<Delete><Quiet>true</Quiet><Object><Key>a</Key></Object></Delete>`))
	f.Add([]byte(`<Delete/>`))
	f.Add([]byte(`<Delete><Object><Key></Key></Object><Object/></Delete>`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		in, ok := parseDeleteBody(raw)
		if ok && (len(in.Objects) < 1 || len(in.Objects) > maxDelete) {
			t.Fatalf("%d objects accepted", len(in.Objects))
		}
		if !ok && in.Objects != nil {
			t.Fatal("objects with a refusal")
		}
	})
}

// The body of the admin API that registers a store: the JSON is read, turned into settings, and checked. Whatever it holds, no panic, and settings that Check accepts have what a store needs.
func FuzzStoreBody(f *testing.F) {
	f.Add([]byte(`{"kind":"s3","endpoint":"http://h","bucket":"b","access_key_id":"k","secret_access_key":"s"}`))
	f.Add([]byte(`{"kind":"mirror","min_acks":2,"nodes":[{"remote":":local:/tmp/x","label":"a"},{"remote":":ftp,host=h:/p"}]}`))
	f.Add([]byte(`{"kind":"mirror","nodes":[{"remote":":"}]}`))
	f.Add([]byte(`{"kind":"s3","encryption":{"key_id":1,"keys":{"1":"0123456789abcdef"}}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var b storeBody
		if json.Unmarshal(data, &b) != nil {
			return
		}
		cfg, sec, err := b.parse()
		if err != nil {
			return
		}
		if why := cfg.Check(sec); why != "" {
			return
		}
		if len(cfg.Nodes) != len(sec.Nodes) && cfg.Kind != "s3" {
			t.Fatalf("%d nodes, %d sets of secrets", len(cfg.Nodes), len(sec.Nodes))
		}
		for _, n := range cfg.Nodes {
			if n.Backend == "" {
				t.Fatalf("a node with no backend passed Check: %+v", n)
			}
		}
	})
}

func FuzzParseRemote(f *testing.F) {
	for _, s := range []string{":local:/tmp/x", ":ftp,host=h,user=u:/p", ":s3,provider=Other:", ":", "x", ":a,b=:c", `:a,b="q:/p`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, remote string) {
		spec, err := store.ParseRemote(remote)
		if err != nil {
			return
		}
		if spec.Options == nil {
			t.Fatalf("%q: no options map", remote)
		}
	})
}
