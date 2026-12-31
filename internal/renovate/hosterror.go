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

package renovate

import (
	"encoding/json"
	"net/url"
)

// msgHostError is the line Renovate logs before it abandons a
// repository for a failed request to an external host.
const msgHostError = "Host error"

// HostError is the request a run failed on, from Renovate's "Host
// error" line: enough to say which request it was and nothing that
// could carry a credential. The line's headers, query string and body
// are never kept.
type HostError struct {
	Method string
	Host   string
	Path   string
	// Code is the error's code ("ECONNRESET"), or its message when it
	// has none.
	Code string
}

// String is "PATCH api.github.com/repos/o/r/pulls/7 (ECONNRESET)".
func (e *HostError) String() string {
	s := e.Host + e.Path
	if e.Method != "" {
		s = e.Method + " " + s
	}
	if e.Code != "" {
		s += " (" + e.Code + ")"
	}
	return s
}

// hostErr is the err object of a "Host error" line or report problem.
type hostErr struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Options struct {
		Method string `json:"method"`
		URL    string `json:"url"`
	} `json:"options"`
}

// parseHostError reads the failing request from a line's err; nil when
// the err names no request.
func parseHostError(raw json.RawMessage) *HostError {
	if len(raw) == 0 {
		return nil
	}
	var e hostErr
	if err := json.Unmarshal(raw, &e); err != nil || e.Options.URL == "" {
		return nil
	}
	u, err := url.Parse(e.Options.URL)
	if err != nil || u.Host == "" {
		return nil
	}
	return &HostError{Method: e.Options.Method, Host: u.Host, Path: u.Path, Code: firstNonEmpty(e.Code, e.Message)}
}
