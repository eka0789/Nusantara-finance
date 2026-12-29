package customer

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var ErrInvalidDocument = errors.New("invalid KYC document")

// PrivateStore holds documents outside the web root and provides short-lived HMAC URLs.
// Production deployments should inject an object-store implementation with a private bucket.
type PrivateStore interface {
	Put(key string, body io.Reader) error
	Open(key string) (io.ReadCloser, error)
	Sign(operation, key string, expires time.Time) string
	// Verify recomputes the signature for the given expiry; callers check expiry separately.
	Verify(operation, key, signature string, expires time.Time) bool
}

type LocalPrivateStore struct {
	root string
	key  []byte
}

func NewLocalPrivateStore(root, signingKey string) (*LocalPrivateStore, error) {
	if root == "" || len(signingKey) < 32 {
		return nil, errors.New("private store root and 32-byte signing key are required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	return &LocalPrivateStore{root: abs, key: []byte(signingKey)}, nil
}
func (s *LocalPrivateStore) path(key string) (string, error) {
	if len(key) < 16 || strings.ContainsAny(key, `/\\`) || strings.Contains(key, "..") {
		return "", ErrInvalidDocument
	}
	p := filepath.Join(s.root, key)
	if filepath.Dir(p) != s.root {
		return "", ErrInvalidDocument
	}
	return p, nil
}
func (s *LocalPrivateStore) Put(key string, body io.Reader) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, body)
	return err
}
func (s *LocalPrivateStore) Open(key string) (io.ReadCloser, error) {
	p, e := s.path(key)
	if e != nil {
		return nil, e
	}
	return os.Open(p)
}
func (s *LocalPrivateStore) Sign(operation, key string, expires time.Time) string {
	return signed(s.key, operation, key, expires)
}
func (s *LocalPrivateStore) Verify(operation, key, signature string, expires time.Time) bool {
	return verifySigned(s.key, operation, key, signature, expires)
}

func validateDocument(contentType string, size, max int64) error {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || (mediaType != "image/jpeg" && mediaType != "image/png" && mediaType != "application/pdf") || size < 1 || size > max {
		return ErrInvalidDocument
	}
	return nil
}
func randomObjectKey() (string, error) {
	b := make([]byte, 24)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func objectURL(base, docID, sig string, expires time.Time) string {
	q := url.Values{"expires": {fmt.Sprint(expires.Unix())}, "signature": {sig}}
	return strings.TrimRight(base, "/") + "/api/v1/customer/documents/" + url.PathEscape(docID) + "?" + q.Encode()
}
func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
