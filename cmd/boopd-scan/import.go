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
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/imports/importrun"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/store"
)

// runImport is `boopd-scan import --source <name> --file <path>`
// (DESIGN-0008 § Commands and chart): the importer from a shell, for
// backfills. It connects as boopd_scan, as the scan worker does, imports
// the one document under the named source and prints the outcome as
// JSON. A rejected document is recorded, and exits 1.
func runImport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", defaultConfigPath, "config file")
	source := fs.String("source", "", "the source block the document is imported under")
	file := fs.String("file", "", "the document; - for stdin")
	repo := fs.String("repo", "", "the subject repository, owner/name or its ID, over anything the document says")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *source == "" || *file == "" {
		return write(stderr, exitUsage, "%s", usage)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	out, err := importFile(ctx, *path, *source, *file, *repo, stderr)
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan import: %v\n", err)
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return write(stderr, exitInvalid, "boopd-scan import: %v\n", err)
	}
	code := exitOK
	if out.Outcome == store.ImportRejectedOutcome {
		code = exitInvalid
	}
	return write(stdout, code, "%s\n", b)
}

func importFile(ctx context.Context, path, source, file, repo string, stderr io.Writer) (*imports.Outcome, error) {
	cfg, err := loadScanConfig(path, stderr)
	if err != nil {
		return nil, err
	}
	cs := cfg.Source(source)
	if cs == nil {
		return nil, fmt.Errorf("%s has no source %q", path, source)
	}
	src := importrun.Source(cs)
	body, err := readDocument(file, src.Limits.MaxDocument)
	if err != nil {
		return nil, err
	}

	mp, _, err := observability.NewMeterProvider()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := mp.Shutdown(context.WithoutCancel(ctx)); err != nil {
			_ = write(stderr, exitInvalid, "boopd-scan import: meter provider shutdown: %v\n", err)
		}
	}()
	metrics, err := observability.NewMetrics(mp)
	if err != nil {
		return nil, err
	}
	st, objects, closeStore, err := openScanStore(ctx, cfg, metrics)
	if err != nil {
		return nil, err
	}
	defer closeStore()

	a, err := importrun.Adapter(cfg, cs, &importrun.AdapterDeps{PURLs: st})
	if err != nil {
		return nil, err
	}
	im := &imports.Importer{Store: st, Repos: imports.StoreRepos(st), Objects: objects}
	return im.Import(ctx, src, a, &imports.Raw{Body: body, Repo: repo, ReceivedAt: time.Now().UTC()})
}

// readDocument reads the file, or stdin for -, up to one byte past max
// so the importer sees, and records, an oversized document.
func readDocument(file string, maxBytes int64) (body []byte, err error) {
	var r io.Reader = os.Stdin
	if file != "-" {
		f, err := os.Open(filepath.Clean(file))
		if err != nil {
			return nil, err
		}
		defer func() {
			if cerr := f.Close(); cerr != nil && err == nil {
				err = cerr
			}
		}()
		r = f
	}
	if maxBytes > 0 {
		r = io.LimitReader(r, maxBytes+1)
	}
	body, err = io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	return body, nil
}
