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

package main

import (
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"

	ggcrregistry "github.com/google/go-containerregistry/pkg/registry"
)

// registryStub is go-containerregistry's in-memory registry under /v2/,
// the image e2e's in-cluster registry (IMPL-0007 14.12). It counts each
// blob fetched (GET) by digest and each manifest read (GET or HEAD) by
// reference, so the e2e can show one pull per digest.
type registryStub struct {
	h         http.Handler
	mu        sync.Mutex
	blobs     map[string]int
	manifests map[string]int
}

// registryState is the /_stub/registry body.
type registryState struct {
	Blobs     map[string]int `json:"blobs"`
	Manifests map[string]int `json:"manifests"`
}

func newRegistryStub() *registryStub {
	return &registryStub{
		h:     ggcrregistry.New(ggcrregistry.Logger(log.New(io.Discard, "", 0))),
		blobs: map[string]int{}, manifests: map[string]int{},
	}
}

func (r *registryStub) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	ref := path.Base(req.URL.Path)
	r.mu.Lock()
	switch {
	case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/blobs/"):
		r.blobs[ref]++
	case (req.Method == http.MethodGet || req.Method == http.MethodHead) && strings.Contains(req.URL.Path, "/manifests/"):
		r.manifests[ref]++
	}
	r.mu.Unlock()
	r.h.ServeHTTP(w, req)
}

func (r *registryStub) state() registryState {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := registryState{Blobs: make(map[string]int, len(r.blobs)), Manifests: make(map[string]int, len(r.manifests))}
	for k, v := range r.blobs {
		s.Blobs[k] = v
	}
	for k, v := range r.manifests {
		s.Manifests[k] = v
	}
	return s
}
