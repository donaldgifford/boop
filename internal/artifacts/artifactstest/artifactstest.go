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

// Package artifactstest starts throwaway S3-compatible object stores
// for integration tests (IMPL-0007 OQ4). It is imported only from tests
// under the integration build tag.
//
// Two stores are offered so one suite can run against both: Floci, an
// AWS emulator that works with the SDK's defaults, and Garage, the
// homelab's store, which needs path-style addressing and checksums only
// when required. Each runs a pinned image through testcontainers-go,
// returns Settings with a bucket ready to use, and is removed when the
// test finishes.
package artifactstest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	"github.com/testcontainers/testcontainers-go/wait"
)

// The pinned images, by tag and digest.
const (
	// renovate: datasource=docker depName=floci/floci
	FlociImage = "floci/floci:2.6.0@sha256:8e4febf54c41f18b68d7970e81143fea68ed5f50c54688fae0f23a122587a7b5"

	// renovate: datasource=docker depName=dxflrs/garage
	GarageImage = "dxflrs/garage:v2.6.0@sha256:4b5a318fc9fe2fbec5d3af590eeafe05d83492e6411266fa0b9e215c20264013"
)

// Bucket is the bucket each store is started with.
const Bucket = "boopd-artifacts"

// Checksum modes, as store.artifacts names them. Empty is the SDK's
// default (when_supported).
const (
	ChecksumWhenSupported = "when_supported"
	ChecksumWhenRequired  = "when_required"
)

// Garage's fixed test credentials. An access key ID is "GK" and 24 hex
// digits, a secret 64 hex digits.
const (
	garageKeyID  = "GK0000000000000000000000b0"
	garageSecret = "00000000000000000000000000000000000000000000000000000000000000b0"
	garageRegion = "garage"
)

// Settings is what a client needs to reach a store: the fields of
// store.artifacts and the credential its Secret would hold.
type Settings struct {
	Endpoint        string
	Bucket          string
	Region          string
	AccessKeyID     string
	SecretAccessKey string

	// PathStyle, RequestChecksum and ResponseChecksum are left at the
	// zero value, the SDK's default, unless the store needs otherwise.
	PathStyle        bool
	RequestChecksum  string
	ResponseChecksum string
}

// Floci runs floci/floci and returns settings at the SDK's defaults,
// with Bucket created.
func Floci(tb testing.TB) Settings {
	tb.Helper()

	ctx := tb.Context()

	ctr, err := testcontainers.Run(ctx, FlociImage,
		testcontainers.WithExposedPorts("4566/tcp"),
		testcontainers.WithWaitStrategy(wait.ForLog("Listening on")),
	)
	testcontainers.CleanupContainer(tb, ctr)
	if err != nil {
		tb.Fatalf("artifactstest: start floci: %v", err)
	}

	endpoint, err := ctr.PortEndpoint(ctx, "4566/tcp", "http")
	if err != nil {
		tb.Fatalf("artifactstest: floci endpoint: %v", err)
	}

	s := Settings{
		Endpoint:        endpoint,
		Bucket:          Bucket,
		Region:          "us-east-1",
		AccessKeyID:     "test",
		SecretAccessKey: "test",
	}
	if _, err := Client(&s).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(Bucket)}); err != nil {
		tb.Fatalf("artifactstest: create bucket on floci: %v", err)
	}

	return s
}

// garageConfig is a one-node Garage with its S3 API on 3900.
const garageConfig = `metadata_dir = "/var/lib/garage/meta"
data_dir = "/var/lib/garage/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "[::]:3901"
rpc_public_addr = "127.0.0.1:3901"
rpc_secret = "00000000000000000000000000000000000000000000000000000000000000a0"

[s3_api]
s3_region = "garage"
api_bind_addr = "[::]:3900"
root_domain = ".s3.garage.localhost"
`

// nodeID matches the line `garage node id -q` prints.
var nodeID = regexp.MustCompile(`^([0-9a-f]{64})@`)

// Garage runs dxflrs/garage as one node, assigns its layout, creates
// Bucket and a key that owns it, and returns the settings Garage
// needs: path-style addressing and both checksums when required.
func Garage(tb testing.TB) Settings {
	tb.Helper()

	ctx := tb.Context()

	ctr, err := testcontainers.Run(ctx, GarageImage,
		testcontainers.WithExposedPorts("3900/tcp"),
		testcontainers.WithFiles(testcontainers.ContainerFile{
			Reader:            strings.NewReader(garageConfig),
			ContainerFilePath: "/etc/garage.toml",
			FileMode:          0o644,
		}),
		testcontainers.WithWaitStrategy(wait.ForLog("S3 API server listening")),
	)
	testcontainers.CleanupContainer(tb, ctr)
	if err != nil {
		tb.Fatalf("artifactstest: start garage: %v", err)
	}

	out := garage(ctx, tb, ctr, "node", "id", "-q")
	var node string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if m := nodeID.FindStringSubmatch(strings.TrimSpace(sc.Text())); m != nil {
			node = m[1]
		}
	}
	if node == "" {
		tb.Fatalf("artifactstest: no node id in %q", out)
	}

	garage(ctx, tb, ctr, "layout", "assign", "-z", "dc1", "-c", "1G", node)
	garage(ctx, tb, ctr, "layout", "apply", "--version", "1")
	garage(ctx, tb, ctr, "bucket", "create", Bucket)
	garage(ctx, tb, ctr, "key", "import", "--yes", "-n", "boopd", garageKeyID, garageSecret)
	garage(ctx, tb, ctr, "bucket", "allow", "--read", "--write", "--owner", Bucket, "--key", "boopd")

	endpoint, err := ctr.PortEndpoint(ctx, "3900/tcp", "http")
	if err != nil {
		tb.Fatalf("artifactstest: garage endpoint: %v", err)
	}

	return Settings{
		Endpoint:         endpoint,
		Bucket:           Bucket,
		Region:           garageRegion,
		AccessKeyID:      garageKeyID,
		SecretAccessKey:  garageSecret,
		PathStyle:        true,
		RequestChecksum:  ChecksumWhenRequired,
		ResponseChecksum: ChecksumWhenRequired,
	}
}

// garage runs the garage CLI in ctr and returns its combined output.
func garage(ctx context.Context, tb testing.TB, ctr testcontainers.Container, args ...string) string {
	tb.Helper()

	code, r, err := ctr.Exec(ctx, append([]string{"/garage"}, args...), tcexec.Multiplexed())
	if err != nil {
		tb.Fatalf("artifactstest: garage %s: %v", strings.Join(args, " "), err)
	}

	out, err := io.ReadAll(r)
	if err != nil {
		tb.Fatalf("artifactstest: read garage %s: %v", strings.Join(args, " "), err)
	}
	if code != 0 {
		tb.Fatalf("artifactstest: garage %s exited %d: %s", strings.Join(args, " "), code, out)
	}

	return string(out)
}

// Client returns an S3 client for s that sets only what s sets.
func Client(s *Settings) *s3.Client {
	return s3.New(s3.Options{
		BaseEndpoint: aws.String(s.Endpoint),
		Region:       s.Region,
		Credentials:  credentials.NewStaticCredentialsProvider(s.AccessKeyID, s.SecretAccessKey, ""),
		UsePathStyle: s.PathStyle,
	}, func(o *s3.Options) {
		if s.RequestChecksum == ChecksumWhenRequired {
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		}
		if s.ResponseChecksum == ChecksumWhenRequired {
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})
}

// String names the store in test output.
func (s *Settings) String() string {
	return fmt.Sprintf("%s/%s", s.Endpoint, s.Bucket)
}
