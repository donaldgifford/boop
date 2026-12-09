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
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// PromptVersion is the prompt in use, prompts/<PromptVersion>.txt. It is
// part of a classification's key (DESIGN-0011 § Providers): a new prompt
// is a new file and a new version, so its classifications are asked
// again and the eval reports the two apart. prompt_test.go pins each
// version's hash, so a prompt cannot change under its version.
const PromptVersion = "v1"

//go:embed prompts/*.txt
var prompts embed.FS

// Prompt is one request's text: the fixed instruction and the user
// message that carries the input. For a systemone classifier System is
// the questions and User the state, both JSON.
type Prompt struct {
	System string
	User   string

	// lines are the release-notes lines a systemone request asks about
	// one by one, in question order.
	lines []string
	// cut is set when the notes were cut to the input cap.
	cut bool
}

// Bytes is the prompt's size, the input cap's measure.
func (p *Prompt) Bytes() int { return len(p.System) + len(p.User) }

// SHA256 is the hash of the prompt input, which is stored in its place
// (DESIGN-0011 OQ8).
func (p *Prompt) SHA256() string {
	h := sha256.New()
	h.Write([]byte(p.System))
	h.Write([]byte{0})
	h.Write([]byte(p.User))
	return hex.EncodeToString(h.Sum(nil))
}

// instruction is the prompt file of version v.
func instruction(v string) (string, error) {
	b, err := prompts.ReadFile("prompts/" + v + ".txt")
	if err != nil {
		return "", fmt.Errorf("prompt %s: %w", v, err)
	}
	return string(b), nil
}

// userMessage is the user turn: the input as a JSON object, so the
// notes are a quoted string that cannot close or reopen a section of
// the prompt.
type userMessage struct {
	Package      string `json:"package"`
	From         string `json:"from"`
	To           string `json:"to"`
	UpdateType   string `json:"update_type"`
	ReleaseNotes string `json:"release_notes"`
}

// BuildPrompt is in's prompt under PromptVersion, with the notes cut on a
// UTF-8 boundary so the whole prompt is at most maxBytes. A cap too small
// for the prompt with no notes at all is an error.
func BuildPrompt(in *Input, maxBytes int) (*Prompt, error) {
	sys, err := instruction(PromptVersion)
	if err != nil {
		return nil, err
	}
	msg := userMessage{Package: in.Package, From: in.From, To: in.To, UpdateType: in.UpdateType, ReleaseNotes: in.Notes}
	for {
		b, err := json.Marshal(&msg)
		if err != nil {
			return nil, err
		}
		p := &Prompt{System: sys, User: string(b)}
		over := p.Bytes() - maxBytes
		if over <= 0 {
			return p, nil
		}
		if msg.ReleaseNotes == "" {
			return nil, fmt.Errorf("the prompt without notes is %d bytes, over the cap of %d", p.Bytes(), maxBytes)
		}
		// JSON escaping can make a byte of notes cost up to six; cutting
		// the overflow and looping converges in a few rounds.
		msg.ReleaseNotes = cut(msg.ReleaseNotes, len(msg.ReleaseNotes)-over)
	}
}

// cut is s cut to at most n bytes on a UTF-8 boundary.
func cut(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
