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

package jobspec

// The scan Job's environment contract (DESIGN-0007 § The scan Job): the
// fetch container reads the token from EnvScanToken, and only it gets
// one; the upload container reads the object store from the
// EnvArtifacts* names and its credential from the SDK's standard
// AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY. boopd-scan's fetch and
// upload subcommands read the same names.
const (
	EnvScanToken                 = "BOOPD_SCAN_TOKEN" //nolint:gosec // G101: a variable name, not a credential
	EnvArtifactsEndpoint         = "BOOPD_ARTIFACTS_ENDPOINT"
	EnvArtifactsBucket           = "BOOPD_ARTIFACTS_BUCKET"
	EnvArtifactsRegion           = "BOOPD_ARTIFACTS_REGION"
	EnvArtifactsPathStyle        = "BOOPD_ARTIFACTS_PATH_STYLE"
	EnvArtifactsRequestChecksum  = "BOOPD_ARTIFACTS_REQUEST_CHECKSUM"
	EnvArtifactsResponseChecksum = "BOOPD_ARTIFACTS_RESPONSE_CHECKSUM"
	// EnvMatchItems is the match Job's batch as JSON (scan.MatchItem),
	// for its fetch and upload containers.
	EnvMatchItems = "BOOPD_MATCH_ITEMS"
)

// ExitTooLarge is the fetch container's exit code for a tarball over
// scans.max_tarball: the scan ends Skipped, reason too-large.
const ExitTooLarge = 3
