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
	"errors"
	"flag"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/scan/registry"
)

// runFetchImage is the image Job's init container (DESIGN-0012 § The
// image Job):
//
//	boopd-scan fetch-image --repository <host/path> --digest <sha256:…> --dest /work/image \
//	  --max-bytes <n> [--mirror <host/path>] [--private <host>]... [--credential-file <file>] [--tools <dir>]
//
// It may fetch only from the repository's own host, or its mirror, and
// never from a non-public address, but for the hosts named by
// --private: the registries declared private, passed only when the
// target is one of them (DESIGN-0012, amended 2026-12-08). An image over the cap exits
// jobspec.ExitTooLarge with nothing pulled, a manifest that is not an
// image jobspec.ExitNotAnImage, and a 429 jobspec.ExitRateLimited with
// the seconds to wait as the termination message.
func runFetchImage(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch-image", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repository := fs.String("repository", "", "registry host and path")
	digest := fs.String("digest", "", "platform manifest digest")
	dest := fs.String("dest", jobspec.ImageDir, "OCI layout directory")
	maxBytes := fs.Int64("max-bytes", 4<<30, "compressed size cap")
	mirror := fs.String("mirror", "", "pull-through cache to fetch from in the host's place")
	credFile := fs.String("credential-file", "", "the host's pull credential")
	tools := fs.String("tools", "", "directory to copy boopd-scan into for the runner's wrapper")
	termLog := fs.String("termination-log", "", "where the size or the wait is written")
	var private []string
	fs.Func("private", "a registry host that may be dialled at a private address; repeatable", func(h string) error {
		if h == "" {
			return errors.New("empty host")
		}
		private = append(private, h)
		return nil
	})
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *repository == "" || *digest == "" {
		return exitUsage
	}
	host := images.Host(*repository)
	ep := registry.Endpoint{Mirror: *mirror}
	if *credFile != "" {
		b, err := os.ReadFile(filepath.Clean(*credFile))
		if err != nil {
			return write(stderr, exitInvalid, "boopd-scan fetch-image: credential: %v\n", err)
		}
		ep.Credential = b
	}
	if *tools != "" {
		if err := copySelf(*tools); err != nil {
			return write(stderr, exitInvalid, "boopd-scan fetch-image: copy to %s: %v\n", *tools, err)
		}
	}
	c := registry.New(&registry.Options{
		Allow: []string{host}, Endpoints: map[string]registry.Endpoint{host: ep}, Private: private,
	})
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	n, err := c.Fetch(ctx, *repository, *digest, *maxBytes, *dest)
	return fetchImageExit(err, n, *termLog, stdout, stderr)
}

func fetchImageExit(err error, n int64, termLog string, stdout, stderr io.Writer) int {
	note := func(s string) {
		if termLog != "" {
			if werr := os.WriteFile(termLog, []byte(s), 0o600); werr != nil {
				write(stderr, 0, "boopd-scan fetch-image: write %s: %v\n", termLog, werr)
			}
		}
	}
	var re *registry.RegistryError
	switch {
	case err == nil:
		note(strconv.FormatInt(n, 10))
		return write(stdout, exitOK, "fetched: %d bytes\n", n)
	case errors.Is(err, registry.ErrTooLarge):
		note(strconv.FormatInt(n, 10))
		return write(stderr, jobspec.ExitTooLarge, "boopd-scan fetch-image: %v\n", err)
	case errors.Is(err, registry.ErrNotAnImage):
		return write(stderr, jobspec.ExitNotAnImage, "boopd-scan fetch-image: %v\n", err)
	case errors.As(err, &re) && re.Reason == effects.ReasonRateLimited:
		note(strconv.FormatInt(int64(re.RetryAfter.Seconds()), 10))
		return write(stderr, jobspec.ExitRateLimited, "boopd-scan fetch-image: %v\n", err)
	default:
		return write(stderr, exitInvalid, "boopd-scan fetch-image: %v\n", err)
	}
}
