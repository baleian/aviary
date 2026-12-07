// Package objectstest provides an in-memory server for the S3 API requests
// that package objects makes, for tests.
package objectstest

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"aviary/supervisor/internal/objects"
)

// Server serves buckets in memory over the S3 API, with path-style
// addressing.
type Server struct {
	*httptest.Server

	mu sync.Mutex
	// objects is keyed by "bucket/key".
	objects map[string][]byte
	down    bool
}

// New starts a server that is closed when the test ends.
func New(t testing.TB) *Server {
	s := &Server{objects: map[string][]byte{}}
	s.Server = httptest.NewServer(s)
	t.Cleanup(s.Close)
	return s
}

// Store returns a store of the server at location, such as s3://bucket/.
func (s *Server) Store(t testing.TB, location string) *objects.Store {
	t.Helper()
	store, err := objects.New(aws.Config{
		Region:      "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""),
	}, location, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(s.URL)
		o.UsePathStyle = true
		o.RetryMaxAttempts = 1
	})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// Keys returns the keys of the bucket that begin with prefix, in order.
func (s *Server) Keys(bucket, prefix string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for name := range s.objects {
		if key, found := strings.CutPrefix(name, bucket+"/"); found && strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}

// Object returns the object of the key in the bucket, if there is one.
func (s *Server) Object(bucket, key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	object, found := s.objects[bucket+"/"+key]
	return object, found
}

// Remove removes the object of the key in the bucket, as a lifecycle rule of
// the bucket does.
func (s *Server) Remove(bucket, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, bucket+"/"+key)
}

// Down makes the server fail every request, as an unreachable store does,
// or serve them again.
func (s *Server) Down(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.down:
		_, _ = io.Copy(io.Discard, r.Body)
		fail(w, http.StatusServiceUnavailable, "ServiceUnavailable")
	case r.Method == http.MethodPut && key != "":
		body, err := io.ReadAll(r.Body)
		if err != nil || int64(len(body)) != r.ContentLength {
			fail(w, http.StatusBadRequest, "IncompleteBody")
			return
		}
		s.objects[bucket+"/"+key] = body
		w.Header().Set("ETag", `"0"`)
	case r.Method == http.MethodGet && key != "":
		object, found := s.objects[bucket+"/"+key]
		if !found {
			fail(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(object)))
		_, _ = w.Write(object)
	default:
		fail(w, http.StatusNotImplemented, "NotImplemented")
	}
}

// fail answers with an S3 API error.
func fail(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_ = xml.NewEncoder(w).Encode(struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
	}{Code: code})
}
