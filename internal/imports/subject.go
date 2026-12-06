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
	"net/url"
	"strconv"
	"strings"
)

// Repo is a repository boopd knows: its GitHub ID and owner/name.
type Repo struct {
	ID   int64
	Slug string
}

// Repos finds the repositories a subject may name; the store is one.
// Each reports false for a repository boopd does not know.
type Repos interface {
	RepoByID(ctx context.Context, id int64) (Repo, bool, error)
	// RepoBySlug matches owner/name case-insensitively.
	RepoBySlug(ctx context.Context, slug string) (Repo, bool, error)
}

// Subject is a resolved subject: the repository, or none with the name
// the document gave, which the import records.
type Subject struct {
	// RepoID is 0 for a subject boopd cannot tie to a repository.
	RepoID int64
	// Name is how the subject was named: owner/name, a URL, an image or
	// an ID. Empty when nothing named it.
	Name string
	// Slug is the subject's owner/name, lower-cased: the repository's
	// when boopd knows it, else as the naming step gave it; empty when
	// nothing named one (an ID boopd does not know, an image, nothing).
	Slug string
	// Step is the step of DESIGN-0008 § Resolving the subject that named
	// it, 1 to 4.
	Step int
}

// Owner is the owner of Slug, lower-cased; empty when there is none.
func (s Subject) Owner() string {
	owner, _, _ := strings.Cut(s.Slug, "/")
	return owner
}

// Matched reports whether the subject is a repository boopd knows.
func (s Subject) Matched() bool { return s.RepoID != 0 }

// Unmatched reports whether something named the subject and boopd does
// not know it.
func (s Subject) Unmatched() bool { return s.RepoID == 0 && s.Name != "" }

// Resolve ties a document to a repository, in the order of DESIGN-0008
// § Resolving the subject:
//
//  1. the repository the caller names (raw.RepoID, raw.Repo);
//  2. the repository the document names: its numeric ID, owner/name or
//     URL;
//  3. the source label of an image the adapter supplies;
//  4. nothing.
//
// The first step that names a subject decides it. A GitHub numeric ID is
// matched by ID, so a renamed repository is found; a name or URL by the
// current owner/name. A repository boopd does not know is never
// created: the subject stays unmatched with its name.
func Resolve(ctx context.Context, repos Repos, raw *Raw, doc *Document) (Subject, error) {
	steps := []naming{
		explicit(raw),
		{id: doc.SubjectRepoID, slug: firstSlug(doc.SubjectRepo, doc.SubjectURL), name: firstNonEmpty(doc.SubjectRepo, doc.SubjectURL)},
		{slug: RepoSlugFromURL(raw.ImageSource), name: firstNonEmpty(raw.ImageSource, raw.Image)},
	}
	for i, s := range steps {
		if s.id == 0 && s.slug == "" && s.name == "" {
			continue
		}
		sub := Subject{Name: s.name, Slug: s.slug, Step: i + 1}
		if sub.Name == "" && s.id != 0 {
			sub.Name = strconv.FormatInt(s.id, 10)
		}
		r, ok, err := lookup(ctx, repos, s.id, s.slug)
		if err != nil {
			return Subject{}, err
		}
		if ok {
			sub.RepoID = r.ID
			if slug := normalizeSlug(r.Slug); slug != "" {
				sub.Slug = slug
			}
		}
		return sub, nil
	}
	return Subject{Step: 4}, nil
}

// naming is how one step names a subject: an ID, owner/name to match,
// and the name to record.
type naming struct {
	id   int64
	slug string
	name string
}

// explicit is step 1: the caller's repository, an ID or owner/name.
func explicit(raw *Raw) naming {
	var s naming
	s.id = raw.RepoID
	name := strings.TrimSpace(raw.Repo)
	s.name = name
	if n, err := strconv.ParseInt(name, 10, 64); err == nil && n > 0 {
		s.id = n
	} else if name != "" {
		s.slug = normalizeSlug(name)
	}
	if s.name == "" && s.id != 0 {
		s.name = strconv.FormatInt(s.id, 10)
	}
	return s
}

func lookup(ctx context.Context, repos Repos, id int64, slug string) (Repo, bool, error) {
	if id != 0 {
		if r, ok, err := repos.RepoByID(ctx, id); err != nil || ok {
			return r, ok, err
		}
	}
	if slug != "" {
		return repos.RepoBySlug(ctx, slug)
	}
	return Repo{}, false, nil
}

func firstSlug(repo, rawURL string) string {
	if s := normalizeSlug(repo); s != "" {
		return s
	}
	return RepoSlugFromURL(rawURL)
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// normalizeSlug is owner/name lower-cased, or empty for anything else.
func normalizeSlug(s string) string {
	owner, name, ok := strings.Cut(strings.TrimSpace(s), "/")
	if !ok || owner == "" || name == "" || strings.ContainsAny(name, "/ ") || strings.Contains(owner, " ") {
		return ""
	}
	return strings.ToLower(owner + "/" + name)
}

// RepoSlugFromURL reads owner/name, lower-cased, from a github.com
// repository URL in the forms SBOMs and SARIF use: https and http,
// git+https, ssh and scp-like git@github.com:owner/name, with or
// without .git and a trailing path. Any other host is no repository
// boopd can know (GitHub only).
func RepoSlugFromURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "git+")
	if rest, ok := strings.CutPrefix(s, "git@github.com:"); ok {
		s = "ssh://git@github.com/" + rest
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return normalizeSlug(parts[0] + "/" + strings.TrimSuffix(parts[1], ".git"))
}

// RepoStore is the store's repository lookups; *store.Store is one.
type RepoStore interface {
	ImportRepoByID(ctx context.Context, id int64) (slug string, ok bool, err error)
	ImportRepoBySlug(ctx context.Context, slug string) (id int64, ok bool, err error)
}

// StoreRepos is Repos over the store.
func StoreRepos(s RepoStore) Repos { return storeRepos{s} }

type storeRepos struct{ s RepoStore }

func (r storeRepos) RepoByID(ctx context.Context, id int64) (Repo, bool, error) {
	slug, ok, err := r.s.ImportRepoByID(ctx, id)
	return Repo{ID: id, Slug: slug}, ok, err
}

func (r storeRepos) RepoBySlug(ctx context.Context, slug string) (Repo, bool, error) {
	id, ok, err := r.s.ImportRepoBySlug(ctx, slug)
	return Repo{ID: id, Slug: slug}, ok, err
}
