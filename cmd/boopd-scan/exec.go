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
	"flag"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/donaldgifford/boop/internal/scan"
)

// exitNotRun is recorded when the runner could not be started.
const exitNotRun = 127

// runExec is the runner containers' wrapper (jobspec's scan Job):
//
//	boopd-scan exec --exit-file /out/<runner>.exit -- <runner command...>
//
// It runs the runner, records its exit code in the exit file and exits
// 0, so one failed runner loses only its own output; upload reads the
// codes. The wrapper's own failure to record is its exit code.
//
// With --report it also writes the code and the end of the runner's
// standard error to that file, a termination message (scan.ExecReport):
// the database Job's update runs this way, so its failure keeps its
// reason and the containers after it still run.
func runExec(ctx context.Context, args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	fs.SetOutput(stderr)
	exitFile := fs.String("exit-file", "", "where to record the runner's exit code")
	stdoutFile := fs.String("stdout", "", "a file the runner's standard output goes to instead")
	report := fs.String("report", "", "a file the exit code and the end of standard error are also written to")
	if err := fs.Parse(args); err != nil || *exitFile == "" || fs.NArg() == 0 {
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
	defer stop()
	argv := fs.Args()
	out := io.Writer(os.Stdout)
	if *stdoutFile != "" {
		f, err := os.Create(filepath.Clean(*stdoutFile))
		if err != nil {
			return write(stderr, exitInvalid, "boopd-scan exec: %v\n", err)
		}
		out = f
		defer func() {
			if err := f.Close(); err != nil {
				_ = write(stderr, 0, "boopd-scan exec: %v\n", err)
			}
		}()
	}
	tail := &tailWriter{max: scan.ExecReportTail}
	code := runOneTo(ctx, argv[0], argv[1:], out, io.MultiWriter(stderr, tail))
	if err := os.WriteFile(filepath.Clean(*exitFile), []byte(strconv.Itoa(code)+"\n"), 0o600); err != nil {
		return write(stderr, exitInvalid, "boopd-scan exec: %v\n", err)
	}
	if *report != "" {
		rep := scan.ExecReport{Code: code}
		if code != 0 {
			rep.Stderr = string(tail.buf)
		}
		if err := os.WriteFile(filepath.Clean(*report), []byte(rep.String()), 0o600); err != nil {
			return write(stderr, exitInvalid, "boopd-scan exec: %v\n", err)
		}
	}
	return exitOK
}

// tailWriter keeps the last max bytes written to it.
type tailWriter struct {
	max int
	buf []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	if over := len(w.buf) - w.max; over > 0 {
		w.buf = append(w.buf[:0], w.buf[over:]...)
	}
	return len(p), nil
}

// copySelf copies this binary to dir/boopd-scan, executable, for the
// runner containers' wrapper.
func copySelf(dir string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "boopd-scan"), data, 0o500) //nolint:gosec // G306: an executable
}

// runTools is the database Job's first container: it copies boopd-scan
// to --dest for the runner's wrapper.
//
//	boopd-scan tools --dest /tools
func runTools(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("tools", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dest := fs.String("dest", "/tools", "directory to copy boopd-scan into")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	if err := copySelf(*dest); err != nil {
		return write(stderr, exitInvalid, "boopd-scan tools: %v\n", err)
	}
	return write(stdout, exitOK, "copied boopd-scan to %s\n", *dest)
}
