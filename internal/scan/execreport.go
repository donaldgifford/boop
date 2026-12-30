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

package scan

import (
	"errors"
	"strconv"
	"strings"
)

// ExecReportTail is how much of a command's standard error an
// ExecReport keeps: well inside the 4096 bytes Kubernetes allows a
// termination message.
const ExecReportTail = 2048

// ErrNoExecReport is ParseExecReport's error for a message that is not
// a report: the wrapper never wrote one.
var ErrNoExecReport = errors.New("scan: no exec report")

// ExecReport is what "boopd-scan exec --report" leaves in a container's
// termination message: the wrapped command's exit code and the end of
// its standard error. The wrapper itself exits 0, so the code is here
// and not in the container's status.
type ExecReport struct {
	Code   int
	Stderr string
}

// String is the report as written: the code on the first line, the
// tail of standard error after it.
func (r ExecReport) String() string {
	tail := r.Stderr
	if len(tail) > ExecReportTail {
		tail = tail[len(tail)-ExecReportTail:]
	}
	return strconv.Itoa(r.Code) + "\n" + tail
}

// ParseExecReport reads a termination message written by String.
func ParseExecReport(message string) (ExecReport, error) {
	first, rest, _ := strings.Cut(message, "\n")
	code, err := strconv.Atoi(first)
	if err != nil {
		return ExecReport{}, ErrNoExecReport
	}
	return ExecReport{Code: code, Stderr: strings.TrimSpace(rest)}, nil
}
