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

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/donaldgifford/boop/internal/findings"
)

// Objects reads the object store: an *artifacts.Client. Get checks the
// object against want, a hex SHA-256.
type Objects interface {
	Get(ctx context.Context, key, want string) ([]byte, error)
}

// ErrNoObjects is returned when an event's data is in the object store
// and the Store or Rebuild was given no Objects.
var ErrNoObjects = errors.New("event data is in the object store, and no object store is configured")

// WithObjects returns s reading the object store through o, for events
// whose data is an object (findings.synced over MaxInlineFindings).
func (s *Store) WithObjects(o Objects) *Store {
	s.objects = o
	return s
}

// load reads the data an event keeps in the object store into the
// payload, before its apply. Events with all their data inline are left
// as they are.
func load(ctx context.Context, o Objects, e *Event) error {
	d, ok := e.Data.(*FindingsSynced)
	if !ok || d.ObjectKey == "" || d.loaded != nil {
		return nil
	}
	if o == nil {
		return fmt.Errorf("event %s (%s): %w", e.Key, e.Kind, ErrNoObjects)
	}

	raw, err := o.Get(ctx, d.ObjectKey, d.SHA256)
	if err != nil {
		return fmt.Errorf("event %s: read %s: %w", e.Key, d.ObjectKey, err)
	}
	var set []findings.Finding
	if err := json.Unmarshal(raw, &set); err != nil {
		return fmt.Errorf("event %s: decode %s: %w", e.Key, d.ObjectKey, err)
	}
	d.loaded = orEmptyFindings(set)

	return nil
}

func orEmptyFindings(s []findings.Finding) []findings.Finding {
	if s == nil {
		return []findings.Finding{}
	}

	return s
}
