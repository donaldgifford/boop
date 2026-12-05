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
//	sbom:<file> -o json [--file <file>]              Grype match
//	db update | db status -o json                    Grype database
//	fs ... --format json [--output <file>] <path>    Trivy
//
// Syft and Trivy pick the fixture tree from the files in the scanned
// directory (go.mod, package.json, requirements.txt, *.tf). Grype picks
// the tree whose recorded SBOM has the same components as the one it is
// given, and reports no matches for any other. Output goes to the named
// file, or to stdout. Environment:
//
//	STUB_FIXTURES   directory of the recordings; default /fixtures
//	STUB_EXIT_CODE  exit code after writing; default 0
//
// It is never published.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
		src, out string
		err      error
	)
	switch {
	case args[0] == "scan":
		src, out, err = syft(args[1:], fixtures)
	case args[0] == "fs":
		src, out, err = trivy(args[1:], fixtures)
	case args[0] == "db":
		src, err = grypeDB(args[1:], fixtures)
	case strings.HasPrefix(args[0], "sbom:"):
		src, out, err = grype(args, fixtures)
	default:
		return fmt.Errorf("unknown invocation %q", strings.Join(args, " "))
	}
	if err != nil || src == "" {
		return err
	}

	return replay(src, out, stdout)
}

// syft handles `scan dir:<path> -o cyclonedx-json[=<file>]`.
func syft(args []string, fixtures string) (src, out string, err error) {
	var dir string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case strings.HasPrefix(a, "dir:"):
			dir = strings.TrimPrefix(a, "dir:")
		case a == "-o" || a == "--output":
			if i+1 < len(args) {
				i++
				if _, file, ok := strings.Cut(args[i], "="); ok {
					out = file
				}
			}
		}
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

// trivy handles `fs [flags] [--output <file>] <path>`.
func trivy(args []string, fixtures string) (src, out string, err error) {
	var dir string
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
		return "", "", errors.New("trivy: no target path")
	}

	tree, err := detect(dir)
	if err != nil {
		return "", "", fmt.Errorf("trivy: %w", err)
	}

	return filepath.Join(fixtures, "trivy", tree+".json"), out, nil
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
	for i := 1; i < len(args); i++ {
		if (args[i] == "--file" || args[i] == "-f") && i+1 < len(args) {
			i++
			out = args[i]
		}
	}

	want, err := components(sbom)
	if err != nil {
		return "", "", fmt.Errorf("grype: %w", err)
	}

	for _, t := range trees {
		got, err := components(filepath.Join(fixtures, "syft", t.name+".cdx.json"))
		if err != nil {
			return "", "", fmt.Errorf("grype: %w", err)
		}
		if len(got) > 0 && slices.Equal(got, want) {
			return filepath.Join(fixtures, "grype", t.name+".json"), out, nil
		}
	}

	// No recording for this SBOM: a document with no matches.
	return filepath.Join(fixtures, "grype", "terraform.json"), out, nil
}

// grypeDB handles `db update` (nothing to do) and `db status`, which
// prints to stdout.
func grypeDB(args []string, fixtures string) (string, error) {
	if len(args) == 0 {
		return "", errors.New("grype db: no subcommand")
	}
	switch args[0] {
	case "update", "check":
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

func hasGlob(pattern string) func(string) bool {
	return func(dir string) bool {
		m, err := filepath.Glob(filepath.Join(dir, pattern))
		return err == nil && len(m) > 0
	}
}

// replay copies src to the file out, or to stdout when out is empty.
func replay(src, out string, stdout io.Writer) error {
	data, err := os.ReadFile(src) //nolint:gosec // G304: a recording under the fixtures directory.
	if err != nil {
		return fmt.Errorf("read recording: %w", err)
	}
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
