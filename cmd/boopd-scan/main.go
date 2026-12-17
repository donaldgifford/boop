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

// Command boopd-scan is boop's security binary (ADR-0010 as amended
// 2026-12-02, IMPL-0007 OQ11): the scan worker that discovers and scans
// repositories with the read-only scan Apps. It ships in this
// repository's release as its own image, off by default behind the
// chart's security.enabled. It also runs the import sources
// (DESIGN-0008): their Schedules, the pulls and the import command, and
// serves the push API (import-api), a role of its own that holds no App
// key and connects as boopd_import. The worker holds the scan Apps' keys
// and the boopd_scan role and never a Renovate App's key; boopd never
// imports its packages.
package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Exit codes.
const (
	exitOK      = 0
	exitInvalid = 1
	exitUsage   = 2
)

const usage = `usage:
  boopd-scan [version]
  boopd-scan worker --config <file>
  boopd-scan import --config <file> --source <name> --file <path|-> [--repo <owner/name|id>]
  boopd-scan import-api --config <file>
  boopd-scan fetch --repo <owner/name> --sha <sha> [--api <url>] [--dest <dir>] [--tools <dir>] [--max-bytes <n>]
  boopd-scan exec --exit-file <file> [--stdout <file>] -- <command...>
  boopd-scan tools [--dest <dir>]
  boopd-scan upload (--repo-id <id> --sha <sha> | --image <digest>) --runners <a,b> [--dir <dir>] [--max-bytes <n>]
  boopd-scan fetch-image --repository <host/path> --digest <digest> [--dest <dir>] [--max-bytes <n>]
      [--mirror <host/path>] [--credential-file <file>] [--tools <dir>]
  boopd-scan match-fetch [--dest <dir>] [--tools <dir>]           (batch in BOOPD_MATCH_ITEMS)
  boopd-scan match --count <n> [--in <dir>] [--out <dir>] -- <command with {in} and {out}...>
  boopd-scan match-upload --runner <name> [--dir <dir>] [--max-bytes <n>]
`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, nil)))
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// roles are the subcommands that take their own flags.
var roles = map[string]func(args []string, stdout, stderr io.Writer) int{
	"worker": runWorker,
	// The database Job's.
	"tools": runTools,
	// The importer from a shell, and the push API (DESIGN-0008).
	"import":     runImport,
	"import-api": runImportAPI,
}

// steps are the scan, match and image Jobs' steps, each a span under
// the activity's when the Job is traced (IMPL-0009 4.5).
var steps = map[string]step{
	"fetch":  runFetch,
	"upload": runUpload,
	// The image Job's (DESIGN-0012).
	"fetch-image": runFetchImage,
	"exec":        runExec,
	// The match Job's (DESIGN-0007 § Matching).
	"match-fetch":  runMatchFetch,
	"match":        runMatch,
	"match-upload": runMatchUpload,
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || len(args) == 1 && args[0] == "version" {
		return write(stdout, exitOK, "boopd-scan %s (%s, %s)\n", version, commit, date)
	}
	if role, ok := roles[args[0]]; ok {
		return role(args[1:], stdout, stderr)
	}
	if s, ok := steps[args[0]]; ok {
		return runStep(args[0], s, args[1:], stdout, stderr, os.Getenv)
	}
	return write(stderr, exitUsage, "%s", usage)
}

// write prints to w and returns code, or exitInvalid if the write fails.
func write(w io.Writer, code int, format string, args ...any) int {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return exitInvalid
	}
	return code
}
