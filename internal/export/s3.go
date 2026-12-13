package export

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Bucket is an S3-compatible bucket, addressed path-style (endpoint/bucket/key), with requests signed by AWS
// Signature Version 4. Stdlib only: the export needs one PUT, not an SDK.
// ponytail: path-style only (AWS, MinIO, SeaweedFS, Ceph, R2 and most others accept it); add virtual-hosted
// addressing if a provider refuses path-style requests.
type Bucket struct {
	Endpoint  string // scheme://host[:port], no path
	Region    string
	Name      string
	AccessKey string
	Secret    string
	HTTP      *http.Client
	retryWait time.Duration // tests: 0 = the default backoff
}

// PutError is a non-2xx answer of the bucket.
type PutError struct {
	Status  int
	Code    string // S3 error code, e.g. AccessDenied, NoSuchBucket, SignatureDoesNotMatch
	Message string
}

func (e *PutError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("bucket answered %d", e.Status)
	}
	return fmt.Sprintf("bucket answered %d %s: %s", e.Status, e.Code, e.Message)
}

// temporary reports whether a retry can help: throttling and server errors.
func (e *PutError) temporary() bool { return e.Status == http.StatusTooManyRequests || e.Status >= 500 }

// putAttempts is how often Put tries an object before it gives up (the job retries the day an hour later).
const putAttempts = 3

// Put stores body under key, replacing an existing object (so a day can be exported again). Network errors,
// throttling and server errors are retried with backoff.
func (b Bucket) Put(ctx context.Context, key string, body []byte, contentType string) error {
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	wait := b.retryWait
	if wait == 0 {
		wait = 2 * time.Second
	}
	var err error
	for i := range putAttempts {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait << (2 * (i - 1))): // 2 s, 8 s
			}
		}
		if err = b.put(ctx, key, body, hash, contentType); err == nil {
			return nil
		}
		var pe *PutError
		if errors.As(err, &pe) && !pe.temporary() {
			return err
		}
	}
	return err
}

func (b Bucket) put(ctx context.Context, key string, body []byte, hash, contentType string) error {
	req, err := b.request(ctx, http.MethodPut, key, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", contentType)
	sign(req, hash, b.AccessKey, b.Secret, b.Region, "s3", time.Now())
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 == 2 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	var x struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	_ = xml.Unmarshal(raw, &x)
	return &PutError{Status: resp.StatusCode, Code: x.Code, Message: x.Message}
}

// emptyHash is the SHA-256 of an empty body.
const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// Get returns the object under key (at most 64 MiB). Session recordings read their chunks with it.
func (b Bucket) Get(ctx context.Context, key string) ([]byte, error) {
	return b.call(ctx, http.MethodGet, key)
}

// Delete removes the object under key; a missing object is no error (S3 answers 204 either way).
func (b Bucket) Delete(ctx context.Context, key string) error {
	_, err := b.call(ctx, http.MethodDelete, key)
	return err
}

// call sends a bodiless signed request and returns the answer's body, or a *PutError for a non-2xx answer.
func (b Bucket) call(ctx context.Context, method, key string) ([]byte, error) {
	req, err := b.request(ctx, method, key, nil)
	if err != nil {
		return nil, err
	}
	sign(req, emptyHash, b.AccessKey, b.Secret, b.Region, "s3", time.Now())
	resp, err := b.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode/100 == 2 {
		return raw, err
	}
	var x struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	_ = xml.Unmarshal(raw, &x)
	return nil, &PutError{Status: resp.StatusCode, Code: x.Code, Message: x.Message}
}

// request builds a path-style request for key; the path is sent exactly as it is signed.
func (b Bucket) request(ctx context.Context, method, key string, body io.Reader) (*http.Request, error) {
	u, err := url.Parse(strings.TrimRight(b.Endpoint, "/"))
	if err != nil {
		return nil, err
	}
	u.Path = "/" + b.Name + "/" + key
	u.RawPath = uriEncode(u.Path, false)
	return http.NewRequestWithContext(ctx, method, u.String(), body)
}

// sign adds the AWS Signature Version 4 headers (X-Amz-Date, X-Amz-Content-Sha256, Authorization) to r. Every header
// already set on r is signed, plus Host. payloadHash is the hex SHA-256 of the body.
func sign(r *http.Request, payloadHash, accessKey, secret, region, service string, t time.Time) {
	amzDate := t.UTC().Format("20060102T150405Z")
	day := amzDate[:8]
	r.Header.Set("X-Amz-Date", amzDate)
	r.Header.Set("X-Amz-Content-Sha256", payloadHash)
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	headers := map[string]string{"host": host}
	for k, vs := range r.Header {
		vals := make([]string, len(vs))
		for i, v := range vs {
			vals[i] = strings.Join(strings.Fields(v), " ")
		}
		headers[strings.ToLower(k)] = strings.Join(vals, ",")
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	slices.Sort(names)
	var canon strings.Builder
	for _, k := range names {
		canon.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")
	creq := r.Method + "\n" + uriEncode(r.URL.Path, false) + "\n" + canonicalQuery(r.URL.Query()) + "\n" +
		canon.String() + "\n" + signed + "\n" + payloadHash
	scope := day + "/" + region + "/" + service + "/aws4_request"
	h := sha256.Sum256([]byte(creq))
	sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(h[:])
	key := []byte("AWS4" + secret)
	for _, part := range []string{day, region, service, "aws4_request"} {
		key = hmacSHA256(key, part)
	}
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+", SignedHeaders="+signed+
		", Signature="+hex.EncodeToString(hmacSHA256(key, sts)))
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// canonicalQuery sorts the parameters by name and value, each URI-encoded.
func canonicalQuery(q url.Values) string {
	var parts []string
	for k, vs := range q {
		for _, v := range vs {
			parts = append(parts, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, "&")
}

// uriEncode percent-encodes every byte except the unreserved characters (A-Z a-z 0-9 - . _ ~) and, unless slash is
// set, "/" (SigV4 rules; S3 does not double-encode paths).
func uriEncode(s string, slash bool) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '.', c == '_', c == '~',
			c == '/' && !slash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
