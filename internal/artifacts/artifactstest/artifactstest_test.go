//go:build integration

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

package artifactstest_test

import (
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/donaldgifford/boop/internal/artifacts/artifactstest"
)

func TestStores(t *testing.T) {
	t.Parallel()

	stores := map[string]func(testing.TB) artifactstest.Settings{
		"floci":  artifactstest.Floci,
		"garage": artifactstest.Garage,
	}

	for name, start := range stores {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := start(t)
			c := artifactstest.Client(&s)
			const key, body = "sbom/test.json", `{"ok":true}`

			if _, err := c.PutObject(t.Context(), &s3.PutObjectInput{
				Bucket: aws.String(s.Bucket),
				Key:    aws.String(key),
				Body:   strings.NewReader(body),
			}); err != nil {
				t.Fatalf("put %s on %s: %v", key, &s, err)
			}

			out, err := c.GetObject(t.Context(), &s3.GetObjectInput{
				Bucket: aws.String(s.Bucket),
				Key:    aws.String(key),
			})
			if err != nil {
				t.Fatalf("get %s on %s: %v", key, &s, err)
			}
			defer out.Body.Close()

			got, err := io.ReadAll(out.Body)
			if err != nil {
				t.Fatalf("read %s: %v", key, err)
			}
			if string(got) != body {
				t.Errorf("body = %q, want %q", got, body)
			}
		})
	}
}
