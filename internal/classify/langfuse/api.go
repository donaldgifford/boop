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

package langfuse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// The public API paths the client calls (IMPL-0009 OQ9).
const (
	pathDatasets        = "/api/public/v2/datasets"
	pathDatasetItems    = "/api/public/dataset-items"
	pathDatasetRunItems = "/api/public/dataset-run-items"
	pathScores          = "/api/public/scores"
)

// Score data types.
const (
	ScoreBoolean     = "BOOLEAN"
	ScoreCategorical = "CATEGORICAL"
)

// apiTimeout bounds one API call.
const apiTimeout = 10 * time.Second

// maxErrorBody is how much of a failed call's body an error quotes.
const maxErrorBody = 512

// Client is a small client for the four parts of Langfuse's public API
// boopd uses: datasets, dataset items, dataset run items and scores.
// It authenticates with the project's public and secret keys.
type Client struct {
	base           string
	public, secret string
	http           *http.Client
}

// NewClient is a client for the Langfuse at baseURL; hc nil is a client
// with apiTimeout.
func NewClient(baseURL, publicKey, secretKey string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: apiTimeout}
	}
	return &Client{base: strings.TrimRight(baseURL, "/"), public: publicKey, secret: secretKey, http: hc}
}

// Dataset is a dataset, created or updated by name.
type Dataset struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Metadata    any    `json:"metadata,omitempty"`
}

// DatasetItem is one dataset item, created or updated by ID.
type DatasetItem struct {
	DatasetName    string `json:"datasetName"`
	ID             string `json:"id"`
	Input          any    `json:"input,omitempty"`
	ExpectedOutput any    `json:"expectedOutput,omitempty"`
	Metadata       any    `json:"metadata,omitempty"`
}

// DatasetRunItem links a trace, or one observation of it, to a dataset
// item as part of the run RunName, which the first item creates.
type DatasetRunItem struct {
	RunName        string `json:"runName"`
	RunDescription string `json:"runDescription,omitempty"`
	DatasetItemID  string `json:"datasetItemId"`
	TraceID        string `json:"traceId"`
	ObservationID  string `json:"observationId,omitempty"`
	Metadata       any    `json:"metadata,omitempty"`
}

// Score is a score on a trace or one observation of it, created or
// updated by ID. A boolean's Value is 1 or 0.
type Score struct {
	ID            string `json:"id"`
	TraceID       string `json:"traceId"`
	ObservationID string `json:"observationId,omitempty"`
	Name          string `json:"name"`
	Value         any    `json:"value"`
	DataType      string `json:"dataType"`
	Comment       string `json:"comment,omitempty"`
	Environment   string `json:"environment,omitempty"`
}

// UpsertDataset creates d or updates the dataset of its name.
func (c *Client) UpsertDataset(ctx context.Context, d *Dataset) error {
	return c.post(ctx, pathDatasets, d)
}

// UpsertDatasetItem creates it or updates the item of its ID.
func (c *Client) UpsertDatasetItem(ctx context.Context, it *DatasetItem) error {
	return c.post(ctx, pathDatasetItems, it)
}

// CreateDatasetRunItem adds ri to its run.
func (c *Client) CreateDatasetRunItem(ctx context.Context, ri *DatasetRunItem) error {
	return c.post(ctx, pathDatasetRunItems, ri)
}

// CreateScore creates s, or updates the score of its ID.
func (c *Client) CreateScore(ctx context.Context, s *Score) error {
	return c.post(ctx, pathScores, s)
}

// ScoreID is the ID of the score name on the trace id: a retry, or a
// later pass, updates the score instead of adding one (DESIGN-0014 §
// Outcomes as scores).
func ScoreID(id trace.TraceID, name string) string {
	h := sha256.Sum256([]byte(id.String() + "\x00" + name))
	return hex.EncodeToString(h[:16])
}

// BoolValue is a boolean score's value.
func BoolValue(b bool) int {
	if b {
		return 1
	}
	return 0
}

// APIError is a call the API answered with a status other than 2xx.
type APIError struct {
	Path   string
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("langfuse: %s answered %d: %s", e.Path, e.Status, e.Body)
}

func (c *Client) post(ctx context.Context, path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("langfuse: encode %s: %w", path, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("langfuse: %s: %w", path, err)
	}
	req.SetBasicAuth(c.public, c.secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("langfuse: %s: %w", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if resp.StatusCode/100 != 2 {
		return &APIError{Path: path, Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	if err != nil {
		return fmt.Errorf("langfuse: read %s: %w", path, err)
	}
	return nil
}
