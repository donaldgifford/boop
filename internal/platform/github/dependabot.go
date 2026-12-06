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

package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// dependabotPageSize is GitHub's largest page of Dependabot alerts.
const dependabotPageSize = 100

// maxDependabotPages caps the pages read for one repository: 10,000
// open alerts.
const maxDependabotPages = 100

// ListDependabotAlerts lists a repository's open Dependabot alerts, as
// GitHub serves each one, following the cursor GitHub pages them by
// (GET /repos/{owner}/{repo}/dependabot/alerts?state=open). The token
// needs the vulnerability_alerts permission ("Dependabot alerts: read").
// A repository with Dependabot alerts off answers 403, which is
// platform.ErrUnauthorized; one the token cannot see, 404.
func (c *Client) ListDependabotAlerts(ctx context.Context, owner, repo string) ([]json.RawMessage, error) {
	q := url.Values{"state": {"open"}, "per_page": {strconv.Itoa(dependabotPageSize)}}
	var all []json.RawMessage
	for range maxDependabotPages {
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
		path := fmt.Sprintf("repos/%s/%s/dependabot/alerts?%s", url.PathEscape(owner), url.PathEscape(repo), q.Encode())
		req, err := c.gh.NewRequest("GET", path, nil)
		if err != nil {
			return nil, fmt.Errorf("github: dependabot alerts of %s/%s: %w", owner, repo, err)
		}
		var page []json.RawMessage
		resp, err := c.gh.Do(ctx, req, &page)
		if err != nil {
			return nil, classifyErr(resp, err)
		}
		all = append(all, page...)
		switch {
		case resp.After != "":
			q.Set("after", resp.After)
		case resp.NextPage != 0:
			q.Set("page", strconv.Itoa(resp.NextPage))
		default:
			return all, nil
		}
	}
	return nil, fmt.Errorf("github: dependabot alerts of %s/%s: more than %d pages", owner, repo, maxDependabotPages)
}
