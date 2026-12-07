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

package observability

import "strings"

// lineBreaks removes the characters that would start a new log line.
var lineBreaks = strings.NewReplacer("\n", "", "\r", "")

// LogSafe strips line breaks from a value a client supplied, before it
// goes into a log record. The JSON handler escapes them already; this
// keeps the record one line for any handler, and tells code scanning
// the value is clean.
func LogSafe(s string) string { return lineBreaks.Replace(s) }
