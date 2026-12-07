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

// Package decode holds boopd's document decoders (IMPL-0007 OQ7, 10.2):
// cyclonedx, spdx, sarif, osv, github-dependabot and boopd. Each is a
// boopd type that embeds the upstream library's document (cyclonedx-go,
// tools-golang, go-sarif, the OSV schema's bindings; github-dependabot
// is GitHub's alert JSON, read with encoding/json) and has one method,
// Document, that returns an imports.Document. Library types stop here:
// no other package imports those libraries, which a test checks. Lookup
// returns the built-in adapter of a format, which decodes and pulls
// nothing.
//
// A decoder refuses what is not its format, including documents the
// library reads but boopd must not take: a CycloneDX BOM without
// bomFormat, an SPDX document that is not SPDX 2, a SARIF log that is
// not 2.1.0 or has no runs, an OSV record with no id, a native document
// with an unknown field or version. What a decoder accepts the importer
// still checks and sanitizes (imports.Sanitize).
package decode
