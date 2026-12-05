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

package api

import (
	"context"
	"net/http"

	"github.com/donaldgifford/boop/internal/api/gen"
)

// The security reads (DESIGN-0006 § API / Interface Changes). The
// contract lands first; the handlers follow with the store's reads.

var errNotImplemented = statusError(http.StatusNotImplemented, "not implemented yet")

// ListFindings lists findings.
func (*server) ListFindings(context.Context, gen.ListFindingsRequestObject) (gen.ListFindingsResponseObject, error) {
	return nil, errNotImplemented
}

// GetFinding reads one finding.
func (*server) GetFinding(context.Context, gen.GetFindingRequestObject) (gen.GetFindingResponseObject, error) {
	return nil, errNotImplemented
}

// GetAdvisory reads one advisory.
func (*server) GetAdvisory(context.Context, gen.GetAdvisoryRequestObject) (gen.GetAdvisoryResponseObject, error) {
	return nil, errNotImplemented
}

// ListRepositoryComponents lists a repository's components.
func (*server) ListRepositoryComponents(
	context.Context, gen.ListRepositoryComponentsRequestObject,
) (gen.ListRepositoryComponentsResponseObject, error) {
	return nil, errNotImplemented
}

// GetRepositorySBOM streams a repository's SBOM.
func (*server) GetRepositorySBOM(
	context.Context, gen.GetRepositorySBOMRequestObject,
) (gen.GetRepositorySBOMResponseObject, error) {
	return nil, errNotImplemented
}

// ListRepositoryScans lists a repository's scans.
func (*server) ListRepositoryScans(
	context.Context, gen.ListRepositoryScansRequestObject,
) (gen.ListRepositoryScansResponseObject, error) {
	return nil, errNotImplemented
}

// GetCapabilities reports the optional features.
func (*server) GetCapabilities(context.Context, gen.GetCapabilitiesRequestObject) (gen.GetCapabilitiesResponseObject, error) {
	return nil, errNotImplemented
}
