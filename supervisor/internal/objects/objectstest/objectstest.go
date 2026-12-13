// Package objectstest provides an in-memory server for the S3 API requests
// that package objects makes, for tests.
package objectstest

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	case r.Method == http.MethodPut && key != "" && r.Header.Get("X-Amz-Copy-Source") != "":
		source, err := url.PathUnescape(strings.TrimPrefix(r.Header.Get("X-Amz-Copy-Source"), "/"))
		object, found := s.objects[source]
		if err != nil || !found {
			fail(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		s.objects[bucket+"/"+key] = slices.Clone(object)
		_, _ = io.WriteString(w, `<CopyObjectResult><ETag>"0"</ETag></CopyObjectResult>`)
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
		if ranged := r.Header.Get("Range"); ranged != "" {
			first, last, fits := within(ranged, len(object))
			if !fits {
				fail(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange")
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", first, last, len(object)))
			w.Header().Set("Content-Length", strconv.Itoa(last-first+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(object[first : last+1])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(object)))
		_, _ = w.Write(object)
	case r.Method == http.MethodDelete && key != "":
		delete(s.objects, bucket+"/"+key)
		w.WriteHeader(http.StatusNoContent)
	default:
		fail(w, http.StatusNotImplemented, "NotImplemented")
	}
}

// within returns the first and the last byte of a range of an object of
// size bytes, as a Range header names it, such as bytes=0-99, bytes=100- or
// bytes=-100, and whether the object has bytes in it.
func within(ranged string, size int) (first, last int, fits bool) {
	from, to, found := strings.Cut(strings.TrimPrefix(ranged, "bytes="), "-")
	if !found {
		return 0, 0, false
	}
	var err error
	switch {
	case from == "":
		last, err = strconv.Atoi(to)
		first, last = max(size-last, 0), size-1
	case to == "":
		first, err = strconv.Atoi(from)
		last = size - 1
	default:
		if first, err = strconv.Atoi(from); err == nil {
			last, err = strconv.Atoi(to)
			last = min(last, size-1)
		}
	}
	return first, last, err == nil && first <= last && first < size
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
