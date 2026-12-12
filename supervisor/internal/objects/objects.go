// Package objects keeps the files that clients upload for messages in the
// installation's object storage, through the S3 API.
package objects

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

var (
	// ErrNotFound means that the key has no object.
	ErrNotFound = errors.New("no such object")
	// ErrRange means that the object has nothing in the range that a read
	// names.
	ErrRange = errors.New("the object has nothing in the range")
)

// Store keeps objects under the prefix of a bucket.
type Store struct {
	client         *s3.Client
	bucket, prefix string
}

// Open returns the store at location, such as s3://bucket/ or
// s3://bucket/prefix/. Its client reads the standard AWS variables, such as
// AWS_REGION, AWS_ENDPOINT_URL and the credentials, and addresses the bucket
// in the path if AWS_S3_USE_PATH_STYLE is true, as Agent Substrate does.
func Open(ctx context.Context, location string) (*Store, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("object storage: %w", err)
	}
	return New(cfg, location, func(o *s3.Options) {
		o.UsePathStyle = os.Getenv("AWS_S3_USE_PATH_STYLE") == "true"
	})
}

// New returns the store at location, with a client of cfg and options.
func New(cfg aws.Config, location string, options ...func(*s3.Options)) (*Store, error) {
	at, err := url.Parse(location)
	if err != nil || at.Scheme != "s3" || at.Host == "" || at.User != nil || at.RawQuery != "" || at.Fragment != "" {
		return nil, fmt.Errorf("object storage: the location must be such as s3://bucket/prefix/, not %q", location)
	}
	prefix := strings.TrimPrefix(at.Path, "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	client := s3.NewFromConfig(cfg, append([]func(*s3.Options){func(o *s3.Options) {
		// Stores other than Amazon S3 may refuse the checksums that the
		// client otherwise adds to every request.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	}}, options...)...)
	return &Store{client: client, bucket: at.Host, prefix: prefix}, nil
}

// Put writes body, of size bytes, as the object of key, in place of the
// object that the key has. The body is streamed in a single request whose
// signature leaves out the payload, so that it is read only once.
func (s *Store) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.bucket, Key: aws.String(s.prefix + key), Body: body, ContentLength: aws.Int64(size),
	}, s3.WithAPIOptions(v4.SwapComputePayloadSHA256ForUnsignedPayloadMiddleware))
	return failure(http.MethodPut, key, err)
}

// Part is an object, or a part of it, that a read returns.
type Part struct {
	Body io.ReadCloser
	// Size is the number of bytes of Body.
	Size int64
	// Range is the part of the object that Body holds, as a Content-Range
	// header names it, if the read names a range.
	Range string
}

// Read returns the object of key, or the part of it that ranged names as an
// HTTP Range header does, such as "bytes=0-99", if it is not empty. The
// caller closes the part's body. It returns ErrNotFound if the key has no
// object, and ErrRange if the object has nothing in the range.
func (s *Store) Read(ctx context.Context, key, ranged string) (Part, error) {
	input := &s3.GetObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key)}
	if ranged != "" {
		input.Range = aws.String(ranged)
	}
	object, err := s.client.GetObject(ctx, input)
	if err != nil {
		return Part{}, failure(http.MethodGet, key, err)
	}
	if object.ContentLength == nil {
		object.Body.Close()
		return Part{}, fmt.Errorf("object storage: GET %s: the answer has no length", key)
	}
	return Part{Body: object.Body, Size: *object.ContentLength, Range: aws.ToString(object.ContentRange)}, nil
}

// Copy writes a copy of the object of from as the object of key to, in place
// of the object that to has. The object storage copies it without sending it
// through the client. It returns ErrNotFound if from has no object.
func (s *Store) Copy(ctx context.Context, from, to string) error {
	source := (&url.URL{Path: s.bucket + "/" + s.prefix + from}).EscapedPath()
	_, err := s.client.CopyObject(ctx, &s3.CopyObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + to), CopySource: &source})
	return failure(http.MethodPut, to, err)
}

// Delete deletes the object of key. A key without an object is not an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &s.bucket, Key: aws.String(s.prefix + key)})
	return failure(http.MethodDelete, key, err)
}

// failure returns the error of a request for key, if any, as ErrNotFound if
// the key has no object, or ErrRange if the object has nothing in the range.
func failure(method, key string, err error) error {
	if err == nil {
		return nil
	}
	var missing *types.NoSuchKey
	var refused smithy.APIError
	switch {
	// A copy reports a missing source by its code alone.
	case errors.As(err, &missing), errors.As(err, &refused) && refused.ErrorCode() == "NoSuchKey":
		err = ErrNotFound
	case errors.As(err, &refused) && refused.ErrorCode() == "InvalidRange":
		err = ErrRange
	}
	return fmt.Errorf("object storage: %s %s: %w", method, key, err)
}
