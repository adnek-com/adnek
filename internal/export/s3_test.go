package export

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The signature examples of the Amazon S3 API reference ("Signature Calculations for the Authorization Header:
// Transferring Payload in a Single Chunk"): credentials AKIAIOSFODNN7EXAMPLE, us-east-1, 20130524T000000Z.
func TestSignAWSExamples(t *testing.T) {
	const (
		access   = "AKIAIOSFODNN7EXAMPLE"
		secret   = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
		empty    = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
		bodyHash = "44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072" // "Welcome to Amazon S3."
	)
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, method, url string
		headers           map[string]string
		payload, want     string
	}{
		{"GET object", http.MethodGet, "https://examplebucket.s3.amazonaws.com/test.txt",
			map[string]string{"Range": "bytes=0-9"}, empty,
			"f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"PUT object", http.MethodPut, "https://examplebucket.s3.amazonaws.com/test$file.text",
			map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"}, bodyHash,
			"98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"GET bucket lifecycle", http.MethodGet, "https://examplebucket.s3.amazonaws.com/?lifecycle", nil, empty,
			"fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"GET bucket (list objects)", http.MethodGet, "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil, empty,
			"34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	} {
		r, _ := http.NewRequest(c.method, c.url, nil)
		for k, v := range c.headers {
			r.Header.Set(k, v)
		}
		sign(r, c.payload, access, secret, "us-east-1", "s3", at)
		got := r.Header.Get("Authorization")
		if !strings.HasSuffix(got, "Signature="+c.want) || !strings.HasPrefix(got, "AWS4-HMAC-SHA256 Credential="+access+"/20130524/us-east-1/s3/aws4_request, SignedHeaders=") {
			t.Errorf("%s: Authorization = %s, want signature %s", c.name, got, c.want)
		}
	}
}

func TestURIEncode(t *testing.T) {
	if got := uriEncode("/p/site=3/date=2026-12-12/events.ndjson.gz", false); got != "/p/site%3D3/date%3D2026-12-12/events.ndjson.gz" {
		t.Errorf("path = %s", got)
	}
	if got := uriEncode("a/b c~", true); got != "a%2Fb%20c~" {
		t.Errorf("query = %s", got)
	}
}

// Put sends the signed path, the body and its hash, and retries server errors but not client errors.
func TestBucketPut(t *testing.T) {
	var calls atomic.Int32
	var gotPath, gotHash, gotAuth string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		gotPath, gotHash, gotAuth = r.URL.EscapedPath(), r.Header.Get("X-Amz-Content-Sha256"), r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		switch {
		case strings.Contains(r.URL.Path, "denied"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `<?xml version="1.0"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		case n == 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	b := Bucket{Endpoint: srv.URL + "/", Region: "eu-central-1", Name: "bkt", AccessKey: "AK", Secret: "SK", HTTP: srv.Client(),
		retryWait: time.Millisecond}
	if err := b.Put(context.Background(), "p/site=3/events.ndjson.gz", []byte("hello"), "application/gzip"); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	if calls.Load() != 2 || gotPath != "/bkt/p/site%3D3/events.ndjson.gz" || string(gotBody) != "hello" ||
		gotHash != hex.EncodeToString(sum[:]) || !strings.Contains(gotAuth, "/eu-central-1/s3/aws4_request") {
		t.Errorf("calls %d path %s body %q hash %s auth %s", calls.Load(), gotPath, gotBody, gotHash, gotAuth)
	}
	calls.Store(10)
	err := b.Put(context.Background(), "denied", nil, "application/gzip")
	if err == nil || err.Error() != "bucket answered 403 AccessDenied: Access Denied" || calls.Load() != 11 {
		t.Errorf("denied = %v after %d calls", err, calls.Load()-10)
	}
}

// Sign is sign for the external integration test (bucket setup, reading objects back).
var Sign = sign

// Get and Delete send signed bodiless requests; a non-2xx answer is a *PutError with the S3 error code.
func TestBucketGetDelete(t *testing.T) {
	store := map[string]string{"/b/k/1": "data"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Content-Sha256") != emptyHash || !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch v, ok := store[r.URL.Path]; {
		case r.Method == http.MethodDelete:
			delete(store, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		case !ok:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code><Message>gone</Message></Error>")
		default:
			_, _ = io.WriteString(w, v)
		}
	}))
	defer srv.Close()
	b := Bucket{Endpoint: srv.URL, Region: "us-east-1", Name: "b", AccessKey: "a", Secret: "s", HTTP: srv.Client()}
	ctx := context.Background()
	if got, err := b.Get(ctx, "k/1"); err != nil || string(got) != "data" {
		t.Fatalf("get = %q, %v", got, err)
	}
	if err := b.Delete(ctx, "k/1"); err != nil {
		t.Fatal(err)
	}
	var pe *PutError
	if _, err := b.Get(ctx, "k/1"); !errors.As(err, &pe) || pe.Code != "NoSuchKey" {
		t.Fatalf("deleted object: %v", err)
	}
}
