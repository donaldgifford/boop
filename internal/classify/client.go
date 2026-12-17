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

package classify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Providers.
const (
	ProviderOpenAI    = "openai-compatible"
	ProviderAnthropic = "anthropic"
	// ProviderSystemOne is TypeSafe's System One API, which serves Jev
	// (DESIGN-0011 § A System One classifier).
	ProviderSystemOne = "systemone"
)

const (
	// DefaultTimeout bounds one request to one endpoint; past it the next
	// endpoint is tried.
	DefaultTimeout = 60 * time.Second
	// maxResponseBytes caps a provider's response envelope; the answer
	// inside it is capped by MaxOutputBytes.
	maxResponseBytes = 1 << 20
	// maxTokens is the answer's token cap. A short object needs far
	// fewer; the margin covers a model that reasons before it answers.
	maxTokens = 2048
)

// Endpoint is one place that serves a classifier's model (DESIGN-0011 §
// Several endpoints for one classifier).
type Endpoint struct {
	Name string
	// URL is the API base: for openai-compatible the one /chat/completions
	// is under (".../v1"), for anthropic the host /v1/messages is under.
	URL string
	// Model is the name this endpoint gives the model.
	Model string
	// Local is true when input sent here stays inside the deployment.
	Local bool
	// APIKey is sent as the provider's credential; empty sends none.
	APIKey string
}

// provider builds one request and reads its answer.
type provider interface {
	// version is what the provider asks under, a prompt or a question
	// set; it is part of a classification's key.
	version() string
	// build is in's request content, held to the input cap.
	build(in *Input, maxBytes int) (*Prompt, error)
	request(ctx context.Context, ep *Endpoint, p *Prompt) (*http.Request, error)
	// answer is the classification's JSON from a 200 response body to p,
	// with the tokens used; an answer cut short, refused or incomplete
	// is ErrOffSchema. Parse checks the JSON either way.
	answer(p *Prompt, body []byte) (string, int, int, error)
}

// prompted is a provider that sends the versioned prompt to a language
// model: openAI and anthropic.
type prompted struct{}

func (prompted) version() string { return PromptVersion }

func (prompted) build(in *Input, maxBytes int) (*Prompt, error) { return BuildPrompt(in, maxBytes) }

// Client is a Classifier over endpoints tried in order.
type Client struct {
	name         string
	providerName string
	endpoints    []Endpoint
	provider     provider
	http         *http.Client
	timeout      time.Duration
	maxInput     int
	// allowPrivate sends private packages to every endpoint.
	allowPrivate bool
}

// Options configures a Client.
type Options struct {
	// Name is the classifier's name.
	Name string
	// Provider is ProviderOpenAI, ProviderAnthropic or ProviderSystemOne.
	Provider string
	// Endpoints in `use` order.
	Endpoints []Endpoint
	// MaxInputBytes caps the prompt (max_input_bytes).
	MaxInputBytes int
	// HTTP is the client requests go through; http.DefaultClient when
	// nil. It must not follow redirects to other hosts with the key.
	HTTP *http.Client
	// Timeout bounds one endpoint's request; DefaultTimeout when zero.
	Timeout time.Duration
	// AllowPrivate lets every endpoint take a private package, local or
	// not (allow_private, DESIGN-0011 OQ4 as amended 2026-12-09).
	AllowPrivate bool
}

// New returns a Client.
func New(o *Options) (*Client, error) {
	var p provider
	switch o.Provider {
	case ProviderOpenAI:
		p = openAI{}
	case ProviderAnthropic:
		p = anthropic{}
	case ProviderSystemOne:
		p = systemOne{}
	default:
		return nil, fmt.Errorf("classifier %q: unknown provider %q", o.Name, o.Provider)
	}
	if len(o.Endpoints) == 0 {
		return nil, fmt.Errorf("classifier %q: no endpoint", o.Name)
	}
	if o.MaxInputBytes <= 0 {
		return nil, fmt.Errorf("classifier %q: no input cap", o.Name)
	}
	c := &Client{
		name: o.Name, providerName: o.Provider, endpoints: append([]Endpoint(nil), o.Endpoints...), provider: p,
		http: o.HTTP, timeout: o.Timeout, maxInput: o.MaxInputBytes, allowPrivate: o.AllowPrivate,
	}
	if c.http == nil {
		c.http = &http.Client{CheckRedirect: NoRedirect}
	}
	if c.timeout <= 0 {
		c.timeout = DefaultTimeout
	}
	return c, nil
}

// NoRedirect refuses redirects, so a key is never sent where the
// configuration did not name. A client passed in Options.HTTP sets it
// as its CheckRedirect.
func NoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Name implements Classifier.
func (c *Client) Name() string { return c.name }

// Provider is the classifier's provider: openai, anthropic or systemone.
func (c *Client) Provider() string { return c.providerName }

// Version implements Classifier: PromptVersion, or QuestionsVersion for
// a systemone classifier.
func (c *Client) Version() string { return c.provider.version() }

// Local implements Classifier.
func (c *Client) Local() bool {
	for i := range c.endpoints {
		if !c.endpoints[i].Local {
			return false
		}
	}
	return true
}

// CanPrivate implements Classifier.
func (c *Client) CanPrivate() bool {
	if c.allowPrivate {
		return true
	}
	for i := range c.endpoints {
		if c.endpoints[i].Local {
			return true
		}
	}
	return false
}

// Classify implements Classifier. The endpoints are tried in order; a
// private package skips every one that is not local. The next is tried
// only after a connection failure, a timeout, a 429 or a 5xx. Any other
// status ends the call with that error, and an answer outside the schema
// with ErrOffSchema, never asking another endpoint.
func (c *Client) Classify(ctx context.Context, in *Input) (Output, Usage, error) {
	p, err := c.provider.build(in, c.maxInput)
	if err != nil {
		return Output{}, Usage{}, err
	}
	u := Usage{InputBytes: p.Bytes(), InputSHA256: p.SHA256()}
	tried := false
	for i := range c.endpoints {
		ep := &c.endpoints[i]
		if in.Private && !ep.Local && !c.allowPrivate {
			continue
		}
		tried = true
		text, inTok, outTok, err := c.call(ctx, ep, p, &u)
		if ctx.Err() != nil {
			return Output{}, u, ctx.Err()
		}
		if errors.Is(err, errRetry) {
			u.Skipped = append(u.Skipped, SkippedEndpoint{Endpoint: ep.Name, Reason: err.Error()})
			continue
		}
		u.Endpoint, u.Model, u.InputTokens, u.OutputTokens = ep.Name, ep.Model, inTok, outTok
		if err != nil {
			return Output{}, u, err
		}
		out, err := Parse([]byte(text))
		return out, u, err
	}
	if !tried {
		return Output{}, u, ErrNoEndpoint
	}
	return Output{}, u, ErrUnavailable
}

// errRetry marks a failure after which the next endpoint is tried; the
// error it wraps says why.
var errRetry = errors.New("try the next endpoint")

type retryError struct{ err error }

func (e retryError) Error() string { return e.err.Error() }
func (retryError) Is(t error) bool { return t == errRetry }
func (e retryError) Unwrap() error { return e.err }

func retry(format string, a ...any) error { return retryError{fmt.Errorf(format, a...)} }

// StatusError is an endpoint's answer with a status that is neither 200
// nor one that moves to the next endpoint, such as a 400 or a 401.
type StatusError struct {
	Endpoint string
	Status   int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("endpoint %s answered %d", e.Endpoint, e.Status)
}

// call sends p to ep and returns the model's answer. u keeps the
// request's body and the raw response.
func (c *Client) call(ctx context.Context, ep *Endpoint, p *Prompt, u *Usage) (string, int, int, error) {
	cctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := c.provider.request(cctx, ep, p)
	if err != nil {
		return "", 0, 0, err
	}
	u.Request, u.Response = requestBody(req), nil
	resp, err := c.http.Do(req)
	if err != nil {
		// A connection failure or a timeout; the endpoint's address may
		// be in err, but never the key.
		return "", 0, 0, retry("request failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	u.Response = body
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return "", 0, 0, retry("status %d", resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return "", 0, 0, &StatusError{Endpoint: ep.Name, Status: resp.StatusCode}
	case err != nil:
		return "", 0, 0, retry("read response: %v", err)
	case len(body) > maxResponseBytes:
		return "", 0, 0, offSchema("response is over %d bytes", maxResponseBytes)
	}
	return c.provider.answer(p, body)
}

// requestBody is a copy of req's body, which postJSON makes replayable.
func requestBody(req *http.Request) []byte {
	if req.GetBody == nil {
		return nil
	}
	rc, err := req.GetBody()
	if err != nil {
		return nil
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return nil
	}
	return b
}

// postJSON is a POST of v to url.
func postJSON(ctx context.Context, url string, v any) (*http.Request, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}
