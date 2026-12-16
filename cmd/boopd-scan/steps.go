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

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/scan"
	_ "github.com/donaldgifford/boop/internal/scan/grype"
	_ "github.com/donaldgifford/boop/internal/scan/syft"
	_ "github.com/donaldgifford/boop/internal/scan/trivy"
)

// runFetch is the scan Job's init container (IMPL-0007 OQ6):
//
//	boopd-scan fetch --api <url> --repo <owner/name> --sha <sha> --dest /src --max-bytes <n>
//
// with the repository-scoped token in BOOPD_SCAN_TOKEN. A tarball over
// the cap exits jobspec.ExitTooLarge.
func runFetch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := &scan.FetchOptions{}
	fs.StringVar(&o.APIURL, "api", "https://api.github.com/", "GitHub API base URL")
	fs.StringVar(&o.Slug, "repo", "", "owner/name")
	fs.StringVar(&o.SHA, "sha", "", "commit")
	fs.StringVar(&o.Dest, "dest", "/src", "directory to unpack into")
	fs.Int64Var(&o.MaxBytes, "max-bytes", 2<<30, "tarball cap")
	tools := fs.String("tools", "", "directory to copy boopd-scan into for the runners' wrapper")
	termLog := fs.String("termination-log", "", "where the tarball's size is written, for the worker's metrics")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || o.Slug == "" || o.SHA == "" {
		return exitUsage
	}
	if !strings.HasSuffix(o.APIURL, "/") {
		o.APIURL += "/"
	}
	o.Token = os.Getenv(jobspec.EnvScanToken)
	if o.Token == "" {
		return write(stderr, exitInvalid, "boopd-scan fetch: %s is not set\n", jobspec.EnvScanToken)
	}
	if *tools != "" {
		if err := copySelf(*tools); err != nil {
			return write(stderr, exitInvalid, "boopd-scan fetch: copy to %s: %v\n", *tools, err)
		}
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	n, err := scan.Fetch(ctx, o)
	if *termLog != "" && n > 0 {
		if werr := os.WriteFile(*termLog, []byte(strconv.FormatInt(n, 10)), 0o600); werr != nil {
			write(stderr, 0, "boopd-scan fetch: write %s: %v\n", *termLog, werr)
		}
	}
	if errors.Is(err, scan.ErrTooLarge) {
		return write(stderr, jobspec.ExitTooLarge, "boopd-scan fetch: %v\n", err)
	}
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan fetch: %v\n", err)
	}
	return write(stdout, exitOK, "fetched %s@%s: %d bytes\n", o.Slug, o.SHA, n)
}

// runUpload is the scan Job's final container. The runner packages
// imported above register themselves, and upload keys each output by
// its runner:
//
//	boopd-scan upload --dir /out --repo-id <id> --sha <sha> --runners syft,trivy
//
// with the object store in the BOOPD_ARTIFACTS_* variables.
func runUpload(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("upload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := &scan.UploadOptions{}
	var runners string
	fs.StringVar(&o.Dir, "dir", "/out", "runner output directory")
	fs.Int64Var(&o.RepoID, "repo-id", 0, "repository id")
	fs.StringVar(&o.SHA, "sha", "", "commit")
	fs.StringVar(&o.Image, "image", "", "platform digest of an image Job, in place of --repo-id and --sha")
	fs.StringVar(&runners, "runners", "", "comma-separated tree runners, in order")
	fs.Int64Var(&o.MaxBytes, "max-bytes", scan.DefaultMaxOutput, "cap per output")
	termLog := fs.String("termination-log", "/dev/termination-log", "where the report is written")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || runners == "" || (o.Image == "" && (o.RepoID == 0 || o.SHA == "")) {
		return exitUsage
	}
	o.Runners = strings.Split(runners, ",")
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	client, err := artifacts.New(ctx, artifactsFromEnv())
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan upload: %v\n", err)
	}
	rep, err := scan.Upload(ctx, client, o)
	writeReport(*termLog, rep, stderr)
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan upload: %v\n", err)
	}
	for _, obj := range rep.Objects {
		if code := write(stdout, exitOK, "uploaded %s %s\n", obj.Key, obj.SHA256); code != exitOK {
			return code
		}
	}
	return exitOK
}

// writeReport writes the upload's report as the container's
// termination message, which the activity reads from the pod status.
func writeReport(path string, rep *scan.Report, stderr io.Writer) {
	if path == "" || rep == nil {
		return
	}
	b, err := json.Marshal(rep)
	if err == nil {
		err = os.WriteFile(filepath.Clean(path), b, 0o600)
	}
	if err != nil {
		_ = write(stderr, 0, "boopd-scan upload: termination message: %v\n", err)
	}
}

// artifactsFromEnv is the object store the upload container is given.
// The credential comes from the SDK's default chain.
func artifactsFromEnv() *artifacts.Config {
	pathStyle, err := strconv.ParseBool(os.Getenv(jobspec.EnvArtifactsPathStyle))
	if err != nil {
		pathStyle = false // unset or not a bool: the SDK's default
	}
	return &artifacts.Config{
		Endpoint:         os.Getenv(jobspec.EnvArtifactsEndpoint),
		Bucket:           os.Getenv(jobspec.EnvArtifactsBucket),
		Region:           os.Getenv(jobspec.EnvArtifactsRegion),
		PathStyle:        pathStyle,
		RequestChecksum:  os.Getenv(jobspec.EnvArtifactsRequestChecksum),
		ResponseChecksum: os.Getenv(jobspec.EnvArtifactsResponseChecksum),
	}
}
