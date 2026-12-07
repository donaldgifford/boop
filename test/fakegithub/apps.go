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

package fakegithub

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// App is a further GitHub App the fake serves beside the default one
// (IMPL-0007 5.10): a scan App with its own installations and webhook
// secret. The fake tells Apps apart by the App JWT's issuer; it checks
// no signature, so every App shares PEM.
type App struct {
	ID            int64
	WebhookSecret string
	Installations []Installation
}

// AddApp serves app beside the default App. Its installations are
// listed only to its JWT; their ids must differ from every other App's,
// as GitHub's do.
func (s *Server) AddApp(app App) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.apps == nil {
		s.apps = map[int64]*App{}
	}
	s.apps[app.ID] = &app
}

// AsApp sends a delivery as app id: its target id and webhook secret.
func AsApp(id int64) DeliverOption { return func(o *deliverOptions) { o.app = id } }

// SetInstallationRate overrides one resource of /rate_limit for tokens
// of one installation; the others keep SetRate's.
func (s *Server) SetInstallationRate(installationID int64, resource string, r Rate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.installRates == nil {
		s.installRates = map[int64]map[string]Rate{}
	}
	if s.installRates[installationID] == nil {
		s.installRates[installationID] = map[string]Rate{}
	}
	s.installRates[installationID][resource] = r
}

// installationsFor is the installations the App that signed r's JWT
// lists: an added App's own, or the default App's. s.mu is held.
func (s *Server) installationsFor(r *http.Request) []Installation {
	if app, ok := s.apps[jwtIssuer(r)]; ok {
		return app.Installations
	}
	return s.installations
}

// appSecret is the webhook secret and target id a delivery as app id
// uses; 0 is the default App. s.mu is held.
func (s *Server) appSecret(id int64) (secret string, appID int64) {
	if app, ok := s.apps[id]; ok && id != 0 {
		return app.WebhookSecret, app.ID
	}
	return s.webhookSecret, s.appID
}

// jwtIssuer is the App id in r's App JWT, or 0. ghinstallation sends
// it as a string; a number is accepted too.
func jwtIssuer(r *http.Request) int64 {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return 0
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return 0
	}
	var claims struct {
		Iss json.RawMessage `json:"iss"`
	}
	if json.Unmarshal(body, &claims) != nil {
		return 0
	}
	iss := strings.Trim(string(claims.Iss), `"`)
	id, err := strconv.ParseInt(iss, 10, 64)
	if err != nil {
		return 0
	}
	return id
}
