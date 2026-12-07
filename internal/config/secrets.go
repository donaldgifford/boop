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

package config

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"

	"github.com/donaldgifford/boop/internal/artifacts"
)

const redacted = "[redacted]"

// Secret holds a value read from a mounted Secret file. It prints, logs
// and marshals as "[redacted]", so it cannot leak through a log line, a
// %v or a Temporal payload by accident; Bytes and Reveal are the only
// way to the value.
type Secret struct {
	value []byte
}

// NewSecret wraps a copy of b, for callers that hold the value already
// (tests, keys from elsewhere).
func NewSecret(b []byte) Secret { return Secret{value: bytes.Clone(b)} }

// Bytes returns a copy of the value.
func (s Secret) Bytes() []byte { return bytes.Clone(s.value) }

// Reveal returns the value as a string.
func (s Secret) Reveal() string { return string(s.value) }

// IsZero reports whether no value was read.
func (s Secret) IsZero() bool { return len(s.value) == 0 }

// String implements fmt.Stringer.
func (Secret) String() string { return redacted }

// GoString implements fmt.GoStringer.
func (Secret) GoString() string { return redacted }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON implements json.Marshaler.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// Path is where the chart mounts the ref: <dir>/<name>/<key>. Name and
// key are validated at load (a DNS subdomain and a Secret key), so
// neither can climb out of dir.
func (r SecretRef) Path(dir string) string {
	return filepath.Join(dir, r.Name, r.Key)
}

// ReadSecrets reads every secret-backed value from the files the refs
// name under SecretsDir: each App's private key and, when configured,
// the Redis URL. It never consults the environment. Call it once at
// worker start; a missing or empty file is an error naming its path.
// Every failure is reported.
func (c *Config) ReadSecrets() error {
	var errs []error
	for _, app := range c.Apps {
		v, err := readSecret(app.PrivateKeySecretRef.Path(c.SecretsDir))
		if err != nil {
			errs = append(errs, fmt.Errorf("app %q private key: %w", app.Name, err))
			continue
		}
		app.PrivateKey = v
	}
	if ref := c.Renovate.RedisSecretRef; ref != nil {
		v, err := readSecret(ref.Path(c.SecretsDir))
		if err != nil {
			errs = append(errs, fmt.Errorf("redis url: %w", err))
		} else {
			c.Renovate.RedisURL = Secret{value: bytes.TrimSpace(v.value)}
		}
	}
	if c.Renovate.RedisEndpoint != "" {
		if err := c.Renovate.composeRedisURL(c.SecretsDir); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ReadWebhookSecrets reads each App's webhook signing secret from the
// file its secret_ref names under SecretsDir, the way ReadSecrets reads
// the App key, trimmed of surrounding whitespace. Ingest calls it at
// start and reads nothing else: it never holds an App key. A missing or
// empty file is an error naming its path; every failure is reported.
func (c *Config) ReadWebhookSecrets() error {
	var errs []error
	for _, app := range c.WebhookApps() {
		v, err := readSecret(app.Webhook.SecretRef.Path(c.SecretsDir))
		if err != nil {
			errs = append(errs, fmt.Errorf("app %q webhook secret: %w", app.Name, err))
			continue
		}
		app.Webhook.Secret = Secret{value: bytes.TrimSpace(v.value)}
	}
	return errors.Join(errs...)
}

// ErrNoStoreDSN is returned by ReadStoreDSN when the file names no ref
// for the DSN a role needs.
var ErrNoStoreDSN = errors.New("store DSN secret ref not configured")

// ReadStoreDSN reads one store DSN from the file ref names under
// SecretsDir, trimmed of surrounding whitespace. what names the ref in
// errors, such as "store.owner_dsn_secret_ref". A role reads only its own
// DSN, once at start.
func (c *Config) ReadStoreDSN(ref *SecretRef, what string) (Secret, error) {
	if ref == nil {
		return Secret{}, fmt.Errorf("%s: %w", what, ErrNoStoreDSN)
	}
	v, err := readSecret(ref.Path(c.SecretsDir))
	if err != nil {
		return Secret{}, fmt.Errorf("%s: %w", what, err)
	}
	return Secret{value: bytes.TrimSpace(v.value)}, nil
}

// ArtifactsConfig returns the object store client's settings from
// store.artifacts, reading the access key pair from its Secret when the
// file names one. It returns nil when the file has no artifacts block.
func (c *Config) ArtifactsConfig() (*artifacts.Config, error) {
	a := c.Store.Artifacts
	if a == nil {
		return nil, nil //nolint:nilnil // no block is no client, not an error
	}
	out := &artifacts.Config{
		Endpoint:         a.Endpoint,
		Bucket:           a.Bucket,
		Region:           a.Region,
		PathStyle:        a.PathStyle,
		RequestChecksum:  a.RequestChecksum,
		ResponseChecksum: a.ResponseChecksum,
	}
	if ref := a.CredentialsSecretRef; ref != nil {
		id, err := readSecret(SecretRef{Name: ref.Name, Key: ArtifactsAccessKeyIDKey}.Path(c.SecretsDir))
		if err != nil {
			return nil, fmt.Errorf("store.artifacts.credentials_secret_ref: %w", err)
		}
		secret, err := readSecret(SecretRef{Name: ref.Name, Key: ArtifactsSecretAccessKeyKey}.Path(c.SecretsDir))
		if err != nil {
			return nil, fmt.Errorf("store.artifacts.credentials_secret_ref: %w", err)
		}
		out.AccessKeyID = string(bytes.TrimSpace(id.value))
		out.SecretAccessKey = string(bytes.TrimSpace(secret.value))
	}
	return out, nil
}

// composeRedisURL builds RedisURL from RedisEndpoint and, when named, the
// password Secret. url.UserPassword escapes the password, so it need not
// be URL-safe. The endpoint's user, if any, is kept.
func (r *Renovate) composeRedisURL(dir string) error {
	u, err := url.Parse(r.RedisEndpoint)
	if err != nil {
		return fmt.Errorf("redis url: %w", err)
	}
	if ref := r.RedisPasswordSecretRef; ref != nil {
		v, err := readSecret(ref.Path(dir))
		if err != nil {
			return fmt.Errorf("redis password: %w", err)
		}
		u.User = url.UserPassword(u.User.Username(), string(bytes.TrimSpace(v.value)))
	}
	r.RedisURL = Secret{value: []byte(u.String())}
	return nil
}

func readSecret(path string) (Secret, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Secret{}, fmt.Errorf("read %s: %w", path, err)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return Secret{}, fmt.Errorf("read %s: file is empty", path)
	}
	return Secret{value: b}, nil
}
