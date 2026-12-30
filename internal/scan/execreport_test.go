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

package scan_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/scan"
)

func TestExecReport(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 3*scan.ExecReportTail) + "\nno space left on device\n"
	msg := scan.ExecReport{Code: 1, Stderr: long}.String()
	if len(msg) > 4096 {
		t.Errorf("report is %d bytes, above a termination message's 4096", len(msg))
	}
	got, err := scan.ParseExecReport(msg)
	if err != nil || got.Code != 1 || !strings.HasSuffix(got.Stderr, "no space left on device") {
		t.Errorf("ParseExecReport() = %+v, %v; want exit 1 and the end of stderr", got, err)
	}
	if got, err := scan.ParseExecReport(scan.ExecReport{}.String()); err != nil || got != (scan.ExecReport{}) {
		t.Errorf("ParseExecReport(success) = %+v, %v", got, err)
	}
	for _, msg := range []string{"", "killed", "{}"} {
		if _, err := scan.ParseExecReport(msg); !errors.Is(err, scan.ErrNoExecReport) {
			t.Errorf("ParseExecReport(%q) err = %v, want ErrNoExecReport", msg, err)
		}
	}
}
