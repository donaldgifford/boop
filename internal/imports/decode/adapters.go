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

package decode

import (
	"bytes"
	"context"
	"maps"
	"slices"

	"github.com/donaldgifford/boop/internal/imports"
)

// Adapter is a built-in adapter that decodes one standard format and
// pulls nothing; documents reach it through the CLI or the push API.
type Adapter struct {
	name   string
	decode func(body []byte) (*imports.Document, error)
}

// Name is the format's name.
func (a Adapter) Name() string { return a.name }

// Pull is imports.ErrNotSupported: a format adapter only decodes.
func (Adapter) Pull(context.Context, string) ([]imports.Raw, string, error) {
	return nil, "", imports.ErrNotSupported
}

// Decode decodes one document of the format.
func (a Adapter) Decode(body []byte) (*imports.Document, error) { return a.decode(body) }

// adapters are the built-in format adapters, by name.
var adapters = map[string]Adapter{
	imports.FormatCycloneDX: {imports.FormatCycloneDX, func(b []byte) (*imports.Document, error) {
		d, err := DecodeCycloneDX(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return d.Document(), nil
	}},
	imports.FormatSPDX: {imports.FormatSPDX, func(b []byte) (*imports.Document, error) {
		d, err := DecodeSPDX(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return d.Document(), nil
	}},
	imports.FormatSARIF: {imports.FormatSARIF, func(b []byte) (*imports.Document, error) {
		d, err := DecodeSARIF(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return d.Document(), nil
	}},
	imports.FormatOSV: {imports.FormatOSV, func(b []byte) (*imports.Document, error) {
		d, err := DecodeOSV(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return d.Document(), nil
	}},
	imports.FormatDependabot: {imports.FormatDependabot, func(b []byte) (*imports.Document, error) {
		d, err := DecodeDependabot(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return d.Document(), nil
	}},
	imports.FormatBoopd: {imports.FormatBoopd, func(b []byte) (*imports.Document, error) {
		d, err := DecodeBoopd(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return d.Document(), nil
	}},
}

// Lookup returns the built-in adapter of a format, and false for none.
func Lookup(format string) (imports.Adapter, bool) {
	a, ok := adapters[format]
	if !ok {
		return nil, false
	}
	return a, true
}

// Formats are the formats the built-in adapters decode, sorted.
func Formats() []string { return slices.Sorted(maps.Keys(adapters)) }
