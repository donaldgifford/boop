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
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/renovate/unsafe"
	"github.com/donaldgifford/boop/internal/workflows"
)

// BuildInput is the one constructor from the config file to the job
// builder (IMPL-0001 task 3.5): the namespace, image and dry-run mode,
// the jobspec.App from the renovate block and the app's secrets, and the
// named profile. A sandboxed profile gets the sandbox block, when there is
// one; without it jobspec refuses the run. An ordinary profile in enforce
// mode gets the floor forced off, and runs.host_users. The RunRenovate activity sets the per-run fields
// (Attempt, TokenSecret, WorkflowID, RunID, deadlines). Option maps are
// deep-copied, so concurrent runs never share nested values.
func (c *Config) BuildInput(app *App, profile string, repo jobspec.Repo) (*jobspec.BuildInput, error) {
	if app == nil {
		return nil, fmt.Errorf("config: no app for repository %d", repo.ID)
	}
	p, ok := c.Profiles[profile]
	if !ok {
		return nil, fmt.Errorf("config: unknown profile %q", profile)
	}
	in := &jobspec.BuildInput{
		Namespace: c.Runs.Namespace,
		Image:     c.Renovate.Image,
		App: jobspec.App{
			Endpoint:     app.Endpoint,
			SharedPreset: c.Renovate.SharedPreset,
			Global:       cloneOptions(c.Renovate.Global),
			LogLevel:     c.Renovate.LogLevel,
			RedisURL:     c.Renovate.RedisURL.Reveal(),
			GitAuthor:    c.Renovate.GitAuthor,
		},
		Repo: repo,
		Profile: jobspec.Profile{
			Name:             p.Name,
			Pod:              clonePod(&p.Pod),
			Renovate:         cloneOptions(p.Renovate),
			Sandboxed:        p.Sandboxed,
			UnsafeExecutions: slices.Clone(p.UnsafeExecutions),
		},
		DryRun: c.Renovate.DryRun,
	}
	switch {
	case p.Sandboxed && c.Sandbox != nil:
		s := c.Sandbox
		in.Sandbox = &jobspec.Sandbox{
			RuntimeClassName:   s.RuntimeClass,
			ServiceAccountName: s.ServiceAccount,
			NodeSelector:       maps.Clone(s.NodeSelector),
			Tolerations:        cloneTolerations(s.Tolerations),
		}
	case !p.Sandboxed:
		if c.FloorMode() == FloorEnforce {
			in.ForceDisable = c.Floor()
		}
		if !c.Runs.HostUsers {
			in.HostUsers = new(false)
		}
	}
	return in, nil
}

// Floor returns the managers that sandbox a repository: the built-in
// floor plus sandbox.floor_add, sorted and without duplicates.
func (c *Config) Floor() []string {
	out := unsafe.Floor()
	if c.Sandbox != nil {
		out = append(out, c.Sandbox.FloorAdd...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// App returns the configured app named name, or nil.
func (c *Config) App(name string) *App {
	for _, a := range c.Apps {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// cloneOptions deep-copies JSON-shaped Renovate options.
func cloneOptions(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneOptions(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = cloneValue(e)
		}
		return out
	default:
		return v
	}
}

func clonePod(p *jobspec.PodOverlay) jobspec.PodOverlay {
	out := jobspec.PodOverlay{
		Labels:                        maps.Clone(p.Labels),
		Annotations:                   maps.Clone(p.Annotations),
		NodeSelector:                  maps.Clone(p.NodeSelector),
		RuntimeClassName:              p.RuntimeClassName,
		TerminationGracePeriodSeconds: p.TerminationGracePeriodSeconds,
		WorkSizeLimit:                 p.WorkSizeLimit,
	}
	if p.Resources != nil {
		out.Resources = p.Resources.DeepCopy()
	}
	out.Tolerations = cloneTolerations(p.Tolerations)
	return out
}

func cloneTolerations(in []corev1.Toleration) []corev1.Toleration {
	if len(in) == 0 {
		return nil
	}
	out := make([]corev1.Toleration, len(in))
	for i := range in {
		in[i].DeepCopyInto(&out[i])
	}
	return out
}

// AnnotationRules builds the package rules that annotate a repository's
// pull requests from its proposed updates (IMPL-0007 13.3, DESIGN-0009
// § Surfaces on GitHub), at disclosure d. They go in the run's global
// config and never in force (INV-0007). One rule per update that fixes
// something:
//
//   - matchPackageNames, and matchCurrentVersion with matchNewValue for a
//     version update, or matchCurrentValue with matchUpdateTypes for a
//     digest or pin update, whose values are equal on both sides;
//   - matchFileNames only when another update of the repository has the
//     same matchers and must not get the same annotation;
//   - addLabels (the generic label; with full, a severity label too) and,
//     with full, a prBodyNotes line naming the advisories. An image
//     update gets the generic label alone and, with full, a note of its
//     counts: "N fixes, M in the base image" (DESIGN-0012).
//
// An update without the values its matchers need (recorded before
// boopd kept them) gets no rule until its next run. Rules are ordered
// most severe first and capped at security.effects.max_rules; dropped
// is the updates the cap left out, in the same order.
func (c *Config) AnnotationRules(updates []effects.Proposed, d Disclosure) (rules []workflows.PackageRule, dropped []effects.UpdateKey) {
	return c.AnnotationRulesUpTo(updates, d, c.MaxRules())
}

// MaxRules is security.effects.max_rules: the generated rules one run is
// sent, annotation and policy together.
func (c *Config) MaxRules() int {
	if c.Security.Effects.MaxRules <= 0 {
		return DefaultEffectsMaxRules
	}
	return c.Security.Effects.MaxRules
}

// AnnotationRulesUpTo is AnnotationRules capped at limit rules instead
// of max_rules: what the policy's rules leave of the shared cap
// (IMPL-0007 15.4).
func (c *Config) AnnotationRulesUpTo(updates []effects.Proposed, d Disclosure, limit int) (
	rules []workflows.PackageRule, dropped []effects.UpdateKey,
) {
	if d != AnnotateLabels && d != AnnotateFull {
		return nil, nil
	}
	out := annotationCandidates(updates, d, c.Security.Annotate.Label)
	slices.SortFunc(out, func(a, b candidate) int { return compareUrgency(a.u, b.u) })
	limit = max(limit, 0)
	for i := range out {
		if i < limit {
			rules = append(rules, out[i].rule)
		} else {
			dropped = append(dropped, out[i].u.UpdateKey)
		}
	}
	return rules, dropped
}

// candidate is one update's generated rule before the cap.
type candidate struct {
	u    *effects.Proposed
	rule workflows.PackageRule
	// annotation is the rule's labels and note, to compare within a
	// matcher group.
	annotation string
}

// annotationCandidates is a rule per update that fixes something, with
// its matchers. Updates with the same matchers form a group; when their
// annotations differ (one fixes nothing, or something else), each rule
// in the group also names its file, else the group shares one rule.
func annotationCandidates(updates []effects.Proposed, d Disclosure, label string) []candidate {
	var cands []candidate
	groups := make(map[ruleKey][]int)
	var order []ruleKey
	for i := range updates {
		u := &updates[i]
		key, ok := matcherKey(u)
		if !ok {
			continue
		}
		cand := candidate{u: u}
		if u.FixesSomething() {
			cand.rule = annotation(u, d, label)
			cand.annotation = strings.Join(cand.rule.AddLabels, ",") + "\x00" + strings.Join(cand.rule.PRBodyNotes, "\x00")
		}
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], len(cands))
		cands = append(cands, cand)
	}
	var out []candidate
	for _, key := range order {
		idx := groups[key]
		split := slices.ContainsFunc(idx[1:], func(i int) bool { return cands[i].annotation != cands[idx[0]].annotation })
		for n, i := range idx {
			cand := cands[i]
			if !cand.u.FixesSomething() || (!split && n > 0) {
				continue
			}
			setMatchers(&cand.rule, cand.u, split)
			out = append(out, cand)
		}
	}
	return out
}

// RuleOptions turns generated rules into BuildInput.PackageRules.
func RuleOptions(rules []workflows.PackageRule) []any {
	if len(rules) == 0 {
		return nil
	}
	out := make([]any, len(rules))
	for i := range rules {
		out[i] = rules[i]
	}
	return out
}

// ruleKey is what a generated rule matches an update by, without the
// file name.
type ruleKey struct {
	name, currentVersion, currentValue, newValue, updateType string
}

// matcherKey is u's matchers: name, current version and new value for a
// version update; name, current value and update type when the values
// are equal (INV-0007). ok is false when u lacks what they need.
func matcherKey(u *effects.Proposed) (ruleKey, bool) {
	if u.PackageName == "" || u.NewValue == "" {
		return ruleKey{}, false
	}
	if u.CurrentValue != "" && u.CurrentValue == u.NewValue {
		if u.UpdateType == "" {
			return ruleKey{}, false
		}
		return ruleKey{name: u.PackageName, currentValue: u.CurrentValue, updateType: u.UpdateType}, true
	}
	if u.CurrentVersion == "" {
		return ruleKey{}, false
	}
	return ruleKey{name: u.PackageName, currentVersion: u.CurrentVersion, newValue: u.NewValue}, true
}

// setMatchers sets r's matchers for u; split adds the file name.
func setMatchers(r *workflows.PackageRule, u *effects.Proposed, split bool) {
	key, _ := matcherKey(u)
	r.MatchPackageNames = []string{matchPattern(key.name)}
	if key.updateType != "" {
		r.MatchCurrentValue = matchPattern(key.currentValue)
		r.MatchUpdateTypes = []string{key.updateType}
	} else {
		r.MatchCurrentVersion = key.currentVersion
		r.MatchNewValue = matchPattern(key.newValue)
	}
	if split {
		r.MatchFileNames = []string{matchPattern(u.PackageFile)}
	}
}

// globChars are the characters Renovate's glob matching (minimatch)
// gives a meaning to.
const globChars = "*?[]{}()!+\\"

// matchPattern is s as a Renovate name or value pattern that matches s
// alone: s itself, or an anchored regex when s would read as a glob,
// a negation or a regex.
func matchPattern(s string) string {
	if !strings.ContainsAny(s, globChars) && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "#") {
		return s
	}
	return "/^" + regexp.QuoteMeta(s) + "$/"
}

// annotation is the labels and note of u's rule at disclosure d: labels
// is the generic label alone; full adds a severity label and a note
// naming the advisories.
func annotation(u *effects.Proposed, d Disclosure, label string) workflows.PackageRule {
	r := workflows.PackageRule{AddLabels: []string{label}}
	if d != AnnotateFull {
		return r
	}
	if len(u.Fixes) == 0 && u.Image != nil {
		// An image update's fixes are counts, not advisories: the note
		// says how many and how many in the base image, and no severity
		// label is added (DESIGN-0012 § Image effects and policy tiers).
		r.PRBodyNotes = []string{imageNote(u.Image)}
		return r
	}
	fixes := slices.Clone(u.Fixes)
	slices.SortFunc(fixes, func(a, b effects.Fix) int {
		if c := cmp.Compare(b.Severity.Rank(), a.Severity.Rank()); c != 0 {
			return c
		}
		return strings.Compare(a.AdvisoryID, b.AdvisoryID)
	})
	fixes = slices.CompactFunc(fixes, func(a, b effects.Fix) bool { return a.AdvisoryID == b.AdvisoryID })
	if top := fixes[0].Severity; top != findings.SeverityUnknown && top != "" {
		r.AddLabels = append(r.AddLabels, label+":"+string(top))
	}
	r.PRBodyNotes = []string{fixNote(fixes)}
	return r
}

// maxNamed caps the advisories a note names.
const maxNamed = 10

// fixNote is the full annotation's note: the count by severity, the
// advisories and which are known to be exploited.
func fixNote(fixes []effects.Fix) string {
	var counts effects.SeverityCounts
	var ids, kev []string
	for i := range fixes {
		counts.Add(fixes[i].Severity)
		if len(ids) < maxNamed {
			ids = append(ids, fixes[i].AdvisoryID)
		}
		if fixes[i].KEV {
			kev = append(kev, fixes[i].AdvisoryID)
		}
	}
	var parts []string
	for _, p := range []struct {
		n    int
		name string
	}{
		{counts.Critical, "critical"},
		{counts.High, "high"},
		{counts.Medium, "medium"},
		{counts.Low, "low"},
		{counts.Unknown, "unrated"},
	} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.name))
		}
	}
	noun := "finding"
	if len(fixes) > 1 {
		noun = "findings"
	}
	named := strings.Join(ids, ", ")
	if more := len(fixes) - len(ids); more > 0 {
		named += fmt.Sprintf(" and %d more", more)
	}
	note := fmt.Sprintf("**boop:** this update fixes %s %s in this repository: %s.", joinAnd(parts), noun, named)
	if len(kev) > 0 {
		note += " Known exploited: " + strings.Join(kev, ", ") + "."
	}
	return note
}

// imageNote is the full annotation's note for an image update.
func imageNote(im *effects.ImageFixes) string {
	note := fmt.Sprintf("**boop:** this image update removes %s from the image.",
		effects.ImageSummary(im.Fixes.Total(), im.Base))
	if im.Remains > 0 {
		note += fmt.Sprintf(" %d remain.", im.Remains)
	}
	return note
}

// joinAnd joins parts as "a, b and c".
func joinAnd(parts []string) string {
	if len(parts) <= 1 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// compareUrgency orders updates most severe first: a known-exploited
// fix, then the highest severity, then the most fixes, then by key.
func compareUrgency(a, b *effects.Proposed) int {
	ka, sa := urgency(a)
	kb, sb := urgency(b)
	switch {
	case ka != kb:
		if ka {
			return -1
		}
		return 1
	case sa != sb:
		return cmp.Compare(sb, sa)
	case len(a.Fixes) != len(b.Fixes):
		return cmp.Compare(len(b.Fixes), len(a.Fixes))
	}
	return cmp.Or(
		strings.Compare(a.Branch, b.Branch),
		strings.Compare(a.PackageFile, b.PackageFile),
		strings.Compare(a.PackageName, b.PackageName),
	)
}

// urgency is whether u fixes a known-exploited advisory, and the
// highest severity it fixes.
func urgency(u *effects.Proposed) (kev bool, rank int) {
	for i := range u.Fixes {
		kev = kev || u.Fixes[i].KEV
		rank = max(rank, u.Fixes[i].Severity.Rank())
	}
	return kev, rank
}
