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

package imports

import (
	"context"
	"errors"
	"time"
)

// ErrNotSupported is Pull's error for an adapter that only decodes: the
// standard formats, which arrive by the CLI or the push API.
var ErrNotSupported = errors.New("the adapter does not pull")

// Adapter fetches from, or decodes the format of, one external tool
// (DESIGN-0008 § The adapter interface).
type Adapter interface {
	// Name is the adapter's name in boopd.hcl's source blocks.
	Name() string
	// Pull returns the documents newer than cursor and the cursor after
	// them. An adapter that only decodes returns ErrNotSupported.
	Pull(ctx context.Context, cursor string) (docs []Raw, next string, err error)
	// Decode turns one document into boopd's terms. It sets Full only
	// when the document is the source's complete view of its subject.
	Decode(body []byte) (*Document, error)
}

// Raw is one document as it arrived, before it is decoded.
type Raw struct {
	Body []byte
	// RepoID or Repo is the subject the caller names: a repository ID,
	// or owner/name or an ID as text (DESIGN-0008 § Resolving the
	// subject, step 1). The CLI's --repo and boopd's own pull adapters
	// set it; it wins over anything the document says.
	RepoID int64
	Repo   string
	// Image and ImageSource are an image reference and the repository
	// URL of its source label, supplied by an adapter (step 3).
	Image       string
	ImageSource string
	// ReceivedAt is when the document arrived; with the source and the
	// body it names the import, so a retried pull imports nothing twice.
	ReceivedAt time.Time
	// Cursor is the adapter's cursor once this document is applied,
	// recorded on the source with the import.
	Cursor string
}
