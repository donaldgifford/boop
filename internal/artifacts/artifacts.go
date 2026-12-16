/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package artifacts keeps boopd's raw artifacts, SBOMs, scanner output
// and imported documents, in one S3-compatible bucket (DESIGN-0006
// § Object storage). Objects are immutable and addressed by the keys
// SBOMKey, ScanKey and ImportKey build. Put records each object's
// SHA-256 and Get checks it, so a changed object is an error, never
// data.
//
// The client is aws-sdk-go-v2 (IMPL-0007 OQ3). It sets only what Config
// sets: addressing style and the two checksum modes stay at the SDK's
// defaults, which are right for AWS S3, unless the store needs otherwise
// (Garage needs path-style addressing and checksums when required).
package artifacts

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/tracing/smithyoteltracing"
	"go.opentelemetry.io/otel"
)

// Checksum modes, as store.artifacts names them. Empty is the SDK's
// default, when_supported.
const (
	ChecksumWhenSupported = "when_supported"
	ChecksumWhenRequired  = "when_required"
)

// metaSHA256 is the user metadata key holding an object's SHA-256.
const metaSHA256 = "sha256"

var (
	// ErrNotFound is returned for a key with no object.
	ErrNotFound = errors.New("artifact not found")
	// ErrChecksum is returned when an object's content does not match
	// its SHA-256.
	ErrChecksum = errors.New("artifact checksum mismatch")
	// ErrInvalidKey is returned for a key that is empty, absolute, or
	// has an empty, "." or ".." segment.
	ErrInvalidKey = errors.New("invalid artifact key")
)

// Config is the client's settings: store.artifacts and the credential
// its Secret holds.
type Config struct {
	// Endpoint is the store's URL; empty is AWS S3.
	Endpoint string
	Bucket   string
	Region   string
	// AccessKeyID and SecretAccessKey are the static credential; empty
	// uses the SDK's default chain.
	AccessKeyID     string
	SecretAccessKey string

	// PathStyle uses path-style addressing; false is the SDK's default,
	// virtual-hosted.
	PathStyle bool
	// RequestChecksum and ResponseChecksum are when_supported or
	// when_required; empty is the SDK's default.
	RequestChecksum  string
	ResponseChecksum string
}

// Object is a stored object's identity.
type Object struct {
	Key string
	// SHA256 is the hex SHA-256 recorded at Put; empty when the object
	// was not written by Put.
	SHA256       string
	Size         int64
	LastModified time.Time
}

// Client reads and writes one bucket.
type Client struct {
	s3     *s3.Client
	bucket string
}

// New returns a client for cfg.
func New(ctx context.Context, cfg *Config) (*Client, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("artifacts: no bucket")
	}

	opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(cfg.Region)}
	if cfg.AccessKeyID != "" {
		opts = append(opts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, "")))
	}
	if cfg.Endpoint != "" {
		opts = append(opts, awsconfig.WithBaseEndpoint(cfg.Endpoint))
	}
	switch cfg.RequestChecksum {
	case "":
	case ChecksumWhenSupported:
		opts = append(opts, awsconfig.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenSupported))
	case ChecksumWhenRequired:
		opts = append(opts, awsconfig.WithRequestChecksumCalculation(aws.RequestChecksumCalculationWhenRequired))
	default:
		return nil, fmt.Errorf("artifacts: request_checksum %q: want %s or %s",
			cfg.RequestChecksum, ChecksumWhenSupported, ChecksumWhenRequired)
	}
	switch cfg.ResponseChecksum {
	case "":
	case ChecksumWhenSupported:
		opts = append(opts, awsconfig.WithResponseChecksumValidation(aws.ResponseChecksumValidationWhenSupported))
	case ChecksumWhenRequired:
		opts = append(opts, awsconfig.WithResponseChecksumValidation(aws.ResponseChecksumValidationWhenRequired))
	default:
		return nil, fmt.Errorf("artifacts: response_checksum %q: want %s or %s",
			cfg.ResponseChecksum, ChecksumWhenSupported, ChecksumWhenRequired)
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("artifacts: load SDK config: %w", err)
	}
	return &Client{
		s3: s3.NewFromConfig(awsCfg, func(o *s3.Options) {
			o.UsePathStyle = cfg.PathStyle
			// One span per S3 call, named by operation, from the SDK's
			// own tracing (IMPL-0009 OQ3, other: otelaws is deprecated),
			// on the global tracer provider: a no-op one with tracing off.
			o.TracerProvider = smithyoteltracing.Adapt(otel.GetTracerProvider())
		}),
		bucket: cfg.Bucket,
	}, nil
}

// Put writes data at key, recording its SHA-256, and returns the object.
func (c *Client) Put(ctx context.Context, key string, data []byte) (Object, error) {
	if err := validKey(key); err != nil {
		return Object{}, err
	}

	sum := sha256.Sum256(data)
	hexSum := hex.EncodeToString(sum[:])
	if _, err := c.s3.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        aws.String(c.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(data),
		ContentLength: aws.Int64(int64(len(data))),
		ContentType:   aws.String("application/json"),
		Metadata:      map[string]string{metaSHA256: hexSum},
	}); err != nil {
		return Object{}, fmt.Errorf("artifacts: put %s: %w", key, err)
	}

	return Object{Key: key, SHA256: hexSum, Size: int64(len(data))}, nil
}

// Get reads the object at key and checks its content against want, a
// hex SHA-256, or against the SHA-256 recorded at Put when want is
// empty. It fails with ErrChecksum on a mismatch, or when there is
// nothing to check against.
func (c *Client) Get(ctx context.Context, key, want string) ([]byte, error) {
	if err := validKey(key); err != nil {
		return nil, err
	}

	out, err := c.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(c.bucket), Key: aws.String(key)})
	if err != nil {
		return nil, fmt.Errorf("artifacts: get %s: %w", key, notFound(err))
	}
	defer out.Body.Close()

	data, err := io.ReadAll(out.Body)
	if err != nil {
		return nil, fmt.Errorf("artifacts: read %s: %w", key, err)
	}

	if want == "" {
		want = out.Metadata[metaSHA256]
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); want == "" || !strings.EqualFold(got, want) {
		return nil, fmt.Errorf("artifacts: %s: %w: have %s, want %q", key, ErrChecksum, got, want)
	}

	return data, nil
}

// Stat returns the object at key without its content.
func (c *Client) Stat(ctx context.Context, key string) (Object, error) {
	if err := validKey(key); err != nil {
		return Object{}, err
	}

	out, err := c.s3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(c.bucket), Key: aws.String(key)})
	if err != nil {
		return Object{}, fmt.Errorf("artifacts: stat %s: %w", key, notFound(err))
	}

	return Object{
		Key:          key,
		SHA256:       out.Metadata[metaSHA256],
		Size:         aws.ToInt64(out.ContentLength),
		LastModified: aws.ToTime(out.LastModified),
	}, nil
}

// Delete removes the object at key. Deleting a missing key succeeds.
func (c *Client) Delete(ctx context.Context, key string) error {
	if err := validKey(key); err != nil {
		return err
	}
	if _, err := c.s3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(c.bucket), Key: aws.String(key)}); err != nil {
		return fmt.Errorf("artifacts: delete %s: %w", key, err)
	}

	return nil
}

// List yields every object under prefix, in key order. The SHA-256 is
// not listed; Stat reads it.
func (c *Client) List(ctx context.Context, prefix string) iter.Seq2[Object, error] {
	return func(yield func(Object, error) bool) {
		p := s3.NewListObjectsV2Paginator(c.s3, &s3.ListObjectsV2Input{
			Bucket: aws.String(c.bucket),
			Prefix: aws.String(prefix),
		})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				yield(Object{}, fmt.Errorf("artifacts: list %s: %w", prefix, err))
				return
			}
			for _, o := range page.Contents {
				if !yield(Object{
					Key:          aws.ToString(o.Key),
					Size:         aws.ToInt64(o.Size),
					LastModified: aws.ToTime(o.LastModified),
				}, nil) {
					return
				}
			}
		}
	}
}

// notFound maps the SDK's missing-object errors to ErrNotFound.
func notFound(err error) error {
	var nsk *types.NoSuchKey
	var nf *types.NotFound
	if errors.As(err, &nsk) || errors.As(err, &nf) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}

	return err
}

// validKey rejects a key that could escape its prefix.
func validKey(key string) error {
	if key == "" || strings.HasPrefix(key, "/") {
		return fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}
	for seg := range strings.SplitSeq(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: %q", ErrInvalidKey, key)
		}
	}

	return nil
}
