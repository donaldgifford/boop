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
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/scan"
)

// matchItems is the batch from EnvMatchItems.
func matchItems() ([]scan.MatchItem, error) {
	var items []scan.MatchItem
	if err := json.Unmarshal([]byte(os.Getenv(jobspec.EnvMatchItems)), &items); err != nil {
		return nil, fmt.Errorf("%s: %w", jobspec.EnvMatchItems, err)
	}
	if len(items) == 0 || len(items) > scan.MaxMatchBatch {
		return nil, fmt.Errorf("%s: %d items, want 1 to %d", jobspec.EnvMatchItems, len(items), scan.MaxMatchBatch)
	}
	return items, nil
}

// runMatchFetch is the match Job's first init container:
//
//	boopd-scan match-fetch --dest /in --tools /tools
//
// It reads each SBOM of the batch in EnvMatchItems from the object
// store into /in/<i>.cdx.json and copies itself to /tools for the
// runner's wrapper.
func runMatchFetch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("match-fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dest := fs.String("dest", "/in", "directory the SBOMs are written to")
	tools := fs.String("tools", "", "directory to copy boopd-scan into for the runner's wrapper")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	items, err := matchItems()
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan match-fetch: %v\n", err)
	}
	if *tools != "" {
		if err := copySelf(*tools); err != nil {
			return write(stderr, exitInvalid, "boopd-scan match-fetch: copy to %s: %v\n", *tools, err)
		}
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	client, err := artifacts.New(ctx, artifactsFromEnv())
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan match-fetch: %v\n", err)
	}
	if err := scan.FetchSBOMs(ctx, client, items, *dest); err != nil {
		return write(stderr, exitInvalid, "boopd-scan match-fetch: %v\n", err)
	}
	return write(stdout, exitOK, "fetched %d SBOMs\n", len(items))
}

// runMatch is the match runner's wrapper:
//
//	boopd-scan match --in /in --out /out --count <n> [--ext .purls] -- <runner command and args...>
//
// For each item it runs the command with {in} and {out} replaced by the
// item's input (an SBOM, or with --ext .purls a purl file) and output file, records the exit code in /out/<i>.exit,
// and goes on: one SBOM the runner fails on loses only its own result.
// It exits 0 unless it cannot record.
func runMatch(ctx context.Context, args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet("match", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "/in", "directory of the SBOMs")
	out := fs.String("out", "/out", "directory of the outputs and exit files")
	count := fs.Int("count", 0, "number of items")
	ext := fs.String("ext", scan.SBOMExt, "the inputs' extension: "+scan.SBOMExt+" or "+scan.PurlsExt)
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 || *count <= 0 || *count > scan.MaxMatchBatch ||
		(*ext != scan.SBOMExt && *ext != scan.PurlsExt) {
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	argv := fs.Args()
	for i := range *count {
		cmdArgs := scan.ExpandArgs(argv[1:], scan.MatchInputExt(*in, i, *ext), scan.MatchOutput(*out, i))
		code := runOne(ctx, argv[0], cmdArgs, stderr)
		if err := os.WriteFile(filepath.Clean(scan.MatchExit(*out, i)), []byte(strconv.Itoa(code)+"\n"), 0o600); err != nil {
			return write(stderr, exitInvalid, "boopd-scan match: %v\n", err)
		}
		if ctx.Err() != nil {
			return exitOK // the deadline: the rest have no exit file
		}
	}
	return exitOK
}

// runOne runs a command and returns its exit code, or exitNotRun.
func runOne(ctx context.Context, name string, args []string, stderr io.Writer) int {
	return runOneTo(ctx, name, args, os.Stdout, stderr)
}

// runOneTo is runOne with the command's standard output to stdout.
func runOneTo(ctx context.Context, name string, args []string, stdout, stderr io.Writer) int {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: the runner command is the Job's own
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	_ = write(stderr, 0, "boopd-scan: %v\n", err)
	return exitNotRun
}

// runMatchUpload is the match Job's final container:
//
//	boopd-scan match-upload --dir /out --runner grype
//
// It stores each item's output under scan/<repo>/<sha>/<runner>.json
// and reports every item's exit code in its termination message.
func runMatchUpload(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("match-upload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "/out", "runner output directory")
	runner := fs.String("runner", "", "the match runner")
	maxBytes := fs.Int64("max-bytes", scan.DefaultMaxOutput, "cap per output")
	termLog := fs.String("termination-log", "/dev/termination-log", "where the report is written")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *runner == "" {
		return exitUsage
	}
	items, err := matchItems()
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan match-upload: %v\n", err)
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	client, err := artifacts.New(ctx, artifactsFromEnv())
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan match-upload: %v\n", err)
	}
	rep, err := scan.UploadMatch(ctx, client, *dir, *runner, items, *maxBytes)
	if rep != nil && *termLog != "" {
		b, merr := json.Marshal(rep)
		if merr == nil {
			merr = os.WriteFile(filepath.Clean(*termLog), b, 0o600)
		}
		if merr != nil {
			_ = write(stderr, 0, "boopd-scan match-upload: termination message: %v\n", merr)
		}
	}
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan match-upload: %v\n", err)
	}
	return write(stdout, exitOK, "uploaded the results of %d SBOMs\n", len(items))
}
