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

// Command stub-scanner stands in for the Syft, Grype and Trivy images
// in boopd's e2e tests (IMPL-0007 task 1.11, OQ5). It replays the real
// output recorded in internal/scan/testdata, which the image carries
// under /fixtures.
//
// The tool is told from the arguments, in the shapes the real images
// take:
//
//	scan dir:<path> -o cyclonedx-json[=<file>]       Syft
//	scan oci-dir:<path> -o cyclonedx-json[=<file>]   Syft over an image
//	sbom:<file> -o json [--file <file>]              Grype match
//	purl:<file> -o json [--file <file>]              Grype purl match
//	db update | db status -o json                    Grype database
//	fs ... --format json [--output <file>] <path>    Trivy
//
// Syft and Trivy pick the fixture tree from the files in the scanned
// directory (package.json with *.tf, go.mod, package.json,
// requirements.txt, *.tf). Over an image's OCI layout, Syft unpacks every
// layer under TMPDIR, as the real one does, and replays the image
// recording its dev.boop.stub-fixture label names (image-from,
// image-to), after holding the tree for its dev.boop.stub-hold
// duration. Grype picks the tree, or image, whose recorded SBOM has
// the same components as the one it is given, and reports no matches for
// any other; given purls, it reports every recorded match whose package
// is one of them. Trivy puts each secret's line back from the scanned
// file, unredacted: the worst a scanner could hand boopd, so the e2e
// shows upload strips it. Output goes to the named file, or to stdout.
//
// The image carries the binary as /syft, /grype and trivy on the PATH,
// the commands boopd's runners name. Environment:
//
//	STUB_FIXTURES   directory of the recordings; default /fixtures
//	STUB_EXIT_CODE  exit code after writing; default 0
//
// `db stub-fail-update` is the stub's own: it leaves a marker in
// GRYPE_DB_CACHE_DIR, after which every `db update` there fails as
// Grype does on a full volume, while `db status` still answers
// (IMPL-0010 6.3).
//
// It is never published.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// trees are the recorded fixture trees, in detection order.
var trees = []struct {
	name   string
	marker func(dir string) bool
}{
	{"mixed", allOf(hasFile("package.json"), hasGlob("*.tf"))},
	{"go", hasFile("go.mod")},
	{"node", hasFile("package.json")},
	{"python", hasFile("requirements.txt")},
	{"terraform", hasGlob("*.tf")},
}

func main() {
	code, err := exitCode(os.Getenv("STUB_EXIT_CODE"))
	if err == nil {
		err = run(os.Args[1:], fixturesDir(os.Getenv("STUB_FIXTURES")), os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "stub-scanner:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

func fixturesDir(v string) string {
	if v == "" {
		return "/fixtures"
	}

	return v
}

func exitCode(v string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("STUB_EXIT_CODE %q: %w", v, err)
	}

	return n, nil
}

// run replays the recording args ask for into the output args name, or
// stdout.
func run(args []string, fixtures string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("no arguments")
	}

	var (
		src, out, dir string
		err           error
	)
	switch {
	case args[0] == "scan":
		src, out, err = syft(args[1:], fixtures)
	case args[0] == "fs":
		src, out, dir, err = trivy(args[1:], fixtures)
	case args[0] == "db":
		src, err = grypeDB(args[1:], fixtures, os.Getenv("GRYPE_DB_CACHE_DIR"))
	case strings.HasPrefix(args[0], "sbom:"):
		src, out, err = grype(args, fixtures)
	case strings.HasPrefix(args[0], "purl:"):
		return grypePurls(args, fixtures, stdout)
	default:
		return fmt.Errorf("unknown invocation %q", strings.Join(args, " "))
	}
	if err != nil || src == "" {
		return err
	}

	data, err := os.ReadFile(src) //nolint:gosec // G304: a recording under the fixtures directory.
	if err != nil {
		return fmt.Errorf("read recording: %w", err)
	}
	if dir != "" {
		if data, err = unredact(data, dir); err != nil {
			return err
		}
	}

	return write(data, out, stdout)
}

// syft handles `scan dir:<path> -o cyclonedx-json[=<file>]`, and
// `scan oci-dir:<path> ...` (ociImage).
func syft(args []string, fixtures string) (src, out string, err error) {
	var dir, layoutDir string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case strings.HasPrefix(a, "dir:"):
			dir = strings.TrimPrefix(a, "dir:")
		case strings.HasPrefix(a, "oci-dir:"):
			layoutDir = strings.TrimPrefix(a, "oci-dir:")
		case a == "-o" || a == "--output":
			if i+1 < len(args) {
				i++
				if _, file, ok := strings.Cut(args[i], "="); ok {
					out = file
				}
			}
		}
	}
	if layoutDir != "" {
		name, err := ociImage(layoutDir)
		if err != nil {
			return "", "", fmt.Errorf("syft: %w", err)
		}
		return filepath.Join(fixtures, "syft", name+".cdx.json"), out, nil
	}
	if dir == "" {
		return "", "", errors.New("syft: no dir: source")
	}

	tree, err := detect(dir)
	if err != nil {
		return "", "", fmt.Errorf("syft: %w", err)
	}

	return filepath.Join(fixtures, "syft", tree+".cdx.json"), out, nil
}

// trivy handles `fs [flags] [--output <file>] <path>`, and returns the
// scanned directory for unredact.
func trivy(args []string, fixtures string) (src, out, dir string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--output" || a == "-o":
			if i+1 < len(args) {
				i++
				out = args[i]
			}
		case strings.HasPrefix(a, "--output="):
			out = strings.TrimPrefix(a, "--output=")
		case strings.HasPrefix(a, "-"):
			// A flag; skip its value when it takes one.
			if !strings.Contains(a, "=") && takesValue(a) && i+1 < len(args) {
				i++
			}
		default:
			dir = a
		}
	}
	if dir == "" {
		return "", "", "", errors.New("trivy: no target path")
	}

	tree, err := detect(dir)
	if err != nil {
		return "", "", "", fmt.Errorf("trivy: %w", err)
	}

	return filepath.Join(fixtures, "trivy", tree+".json"), out, dir, nil
}

// unredact puts back each secret's cause lines from the scanned file in
// dir, where the file is there: Trivy redacts the match, and boopd must
// not rely on it. Every other field is the recording's.
func unredact(data []byte, dir string) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("trivy: decode recording: %w", err)
	}
	changed := false
	for _, res := range field[[]any](doc, "Results") {
		target := field[string](res, "Target")
		secrets := field[[]any](res, "Secrets")
		if target == "" || len(secrets) == 0 {
			continue
		}
		//nolint:gosec // G304: a file in the scanned directory, by the recording's target.
		raw, err := os.ReadFile(filepath.Join(dir, filepath.Clean("/"+target)))
		if err != nil {
			continue // not in this tree: the recording stands
		}
		lines := strings.Split(string(raw), "\n")
		for _, sec := range secrets {
			if unredactSecret(sec, lines) {
				changed = true
			}
		}
	}
	if !changed {
		return data, nil
	}

	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("trivy: encode: %w", err)
	}

	return out, nil
}

// unredactSecret sets one secret's Match and its cause lines to the
// file's lines, and reports whether it changed anything.
func unredactSecret(sec any, lines []string) bool {
	m, ok := sec.(map[string]any)
	start := field[float64](sec, "StartLine")
	if !ok || start < 1 || int(start) > len(lines) {
		return false
	}
	m["Match"] = lines[int(start)-1]
	for _, l := range field[[]any](m["Code"], "Lines") {
		line, ok := l.(map[string]any)
		n := field[float64](l, "Number")
		if ok && field[bool](l, "IsCause") && n >= 1 && int(n) <= len(lines) {
			line["Content"] = lines[int(n)-1]
			line["Highlighted"] = lines[int(n)-1]
		}
	}

	return true
}

// field is the JSON object v's key as a T, or T's zero value.
func field[T any](v any, key string) T {
	var zero T
	m, ok := v.(map[string]any)
	if !ok {
		return zero
	}
	x, ok := m[key].(T)
	if !ok {
		return zero
	}

	return x
}

// takesValue reports whether a Trivy flag is followed by its value.
func takesValue(flag string) bool {
	switch flag {
	case "--quiet", "-q", "--offline-scan", "--skip-db-update", "--skip-check-update",
		"--skip-java-db-update", "--no-progress", "--exit-on-eol", "--disable-telemetry":
		return false
	}

	return true
}

// grype handles `sbom:<file> -o json [--file <file>]`.
func grype(args []string, fixtures string) (src, out string, err error) {
	sbom := strings.TrimPrefix(args[0], "sbom:")
	out = fileFlag(args[1:])

	want, err := components(sbom)
	if err != nil {
		return "", "", fmt.Errorf("grype: %w", err)
	}

	names := make([]string, 0, len(trees)+len(imageFixtures))
	for _, t := range trees {
		names = append(names, t.name)
	}
	for _, name := range append(names, imageFixtures...) {
		got, err := components(filepath.Join(fixtures, "syft", name+".cdx.json"))
		if errors.Is(err, fs.ErrNotExist) && slices.Contains(imageFixtures, name) {
			// The image recordings ship in the image, not beside the trees.
			continue
		}
		if err != nil {
			return "", "", fmt.Errorf("grype: %w", err)
		}
		if len(got) > 0 && slices.Equal(got, want) {
			return filepath.Join(fixtures, "grype", name+".json"), out, nil
		}
	}

	// No recording for this SBOM: a document with no matches.
	return filepath.Join(fixtures, "grype", "terraform.json"), out, nil
}

// fileFlag is grype's --file (-f) value in args, if any.
func fileFlag(args []string) string {
	var out string
	for i := 0; i < len(args); i++ {
		if (args[i] == "--file" || args[i] == "-f") && i+1 < len(args) {
			i++
			out = args[i]
		}
	}

	return out
}

// grypePurls handles `purl:<file> -o json [--file <file>]`: every
// recorded match whose package's purl is a line of the file, once, in
// grype's document shape.
func grypePurls(args []string, fixtures string, stdout io.Writer) error {
	out := fileFlag(args[1:])
	raw, err := os.ReadFile(strings.TrimPrefix(args[0], "purl:")) //nolint:gosec // G304: the stub reads the path it is given.
	if err != nil {
		return fmt.Errorf("grype: read purls: %w", err)
	}
	want := map[string]bool{}
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			want[l] = true
		}
	}

	var doc map[string]any
	matches := []any{}
	seen := map[string]bool{}
	for _, t := range trees {
		data, err := os.ReadFile(filepath.Join(fixtures, "grype", t.name+".json")) //nolint:gosec // G304: a recording.
		if err != nil {
			return fmt.Errorf("grype: read recording: %w", err)
		}
		var rec map[string]any
		if err := json.Unmarshal(data, &rec); err != nil {
			return fmt.Errorf("grype: decode recording %s: %w", t.name, err)
		}
		if doc == nil {
			doc = rec
		}
		for _, m := range field[[]any](rec, "matches") {
			purl, id := matchKey(m)
			if key := purl + " " + id; want[purl] && !seen[key] {
				seen[key] = true
				matches = append(matches, m)
			}
		}
	}
	doc["matches"] = matches
	doc["source"] = map[string]any{"type": "purl-file", "target": strings.TrimPrefix(args[0], "purl:")}
	data, err := json.MarshalIndent(doc, "", " ")
	if err != nil {
		return fmt.Errorf("grype: encode: %w", err)
	}

	return write(data, out, stdout)
}

// matchKey is a grype match's package purl and vulnerability id.
func matchKey(m any) (purl, id string) {
	return field[string](field[map[string]any](m, "artifact"), "purl"),
		field[string](field[map[string]any](m, "vulnerability"), "id")
}

// failUpdateMarker in the database directory makes `db update` fail.
const failUpdateMarker = "stub-fail-update"

// grypeDB handles `db update` (nothing to do, or a failure once
// `db stub-fail-update` left its marker in cache) and `db status`,
// which prints to stdout.
func grypeDB(args []string, fixtures, cache string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("grype db: no subcommand")
	}
	marker := filepath.Join(cache, failUpdateMarker)
	switch args[0] {
	case "stub-fail-update":
		return "", os.WriteFile(marker, nil, 0o600) //nolint:gosec // G703: a test stub writes where it is pointed.
	case "update":
		if _, err := os.Stat(marker); err == nil { //nolint:gosec // G703: as above.
			return "", fmt.Errorf("unable to update vulnerability database: write %s: no space left on device",
				filepath.Join(cache, "grype-db-download", "vulnerability.db"))
		}
		return "", nil
	case "check":
		return "", nil
	case "status":
		return filepath.Join(fixtures, "grype", "db-status.json"), nil
	default:
		return "", fmt.Errorf("grype db: unknown subcommand %q", args[0])
	}
}

// components reads the sorted purls of a CycloneDX document.
func components(path string) ([]string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304, G703: a test stub reads the path it is given.
	if err != nil {
		return nil, fmt.Errorf("read sbom: %w", err)
	}

	var doc struct {
		Components []struct {
			PURL string `json:"purl"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}

	purls := make([]string, 0, len(doc.Components))
	for _, c := range doc.Components {
		if c.PURL != "" {
			purls = append(purls, c.PURL)
		}
	}
	slices.Sort(purls)

	return purls, nil
}

// detect names the fixture tree whose marker file is in dir.
func detect(dir string) (string, error) {
	for _, t := range trees {
		if t.marker(dir) {
			return t.name, nil
		}
	}

	return "", fmt.Errorf("no fixture tree matches %s", dir)
}

func hasFile(name string) func(string) bool {
	return func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, name)) //nolint:gosec // G703: the scanned directory is the stub's argument.
		return err == nil
	}
}

func allOf(markers ...func(string) bool) func(string) bool {
	return func(dir string) bool {
		for _, m := range markers {
			if !m(dir) {
				return false
			}
		}
		return true
	}
}

func hasGlob(pattern string) func(string) bool {
	return func(dir string) bool {
		m, err := filepath.Glob(filepath.Join(dir, pattern))
		return err == nil && len(m) > 0
	}
}

// write writes data to the file out, or to stdout when out is empty.
func write(data []byte, out string, stdout io.Writer) error {
	if out == "" {
		if _, err := stdout.Write(data); err != nil {
			return fmt.Errorf("write stdout: %w", err)
		}

		return nil
	}
	//nolint:gosec // G703: a test stub writes where its arguments say.
	if err := os.WriteFile(out, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", out, err)
	}

	return nil
}
