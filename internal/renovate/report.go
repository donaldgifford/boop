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

package renovate

import (
	"encoding/json"
	"slices"
)

// report is the "Printing report" line's report field:
// {problems, repositories: {"<slug>": {problems, branches, packageFiles}}}.
type report struct {
	Problems     []reportProblem              `json:"problems"`
	Repositories map[string]*repositoryReport `json:"repositories"`
}

type repositoryReport struct {
	Problems     []reportProblem                `json:"problems"`
	Branches     []reportBranch                 `json:"branches"`
	PackageFiles map[string][]reportPackageFile `json:"packageFiles"`
}

type reportProblem struct {
	Level   int    `json:"level"`
	Msg     string `json:"msg"`
	Message string `json:"message"`
	// Err is the failed request of a "Host error" problem.
	Err json.RawMessage `json:"err"`
}

// hostError is the request a "Host error" problem failed on, or nil.
func (p *reportProblem) hostError() *HostError {
	if p.Msg != msgHostError {
		return nil
	}
	return parseHostError(p.Err)
}

type reportBranch struct {
	BranchName string          `json:"branchName"`
	PRNo       json.RawMessage `json:"prNo"`
	Result     string          `json:"result"`
	Upgrades   []reportUpgrade `json:"upgrades"`
}

type reportUpgrade struct {
	Datasource     string `json:"datasource"`
	DepName        string `json:"depName"`
	PackageName    string `json:"packageName"`
	PackageFile    string `json:"packageFile"`
	UpdateType     string `json:"updateType"`
	CurrentVersion string `json:"currentVersion"`
	CurrentValue   string `json:"currentValue"`
	NewVersion     string `json:"newVersion"`
	NewValue       string `json:"newValue"`
	CurrentDigest  string `json:"currentDigest"`
	NewDigest      string `json:"newDigest"`
}

type reportPackageFile struct {
	PackageFile string      `json:"packageFile"`
	Deps        []reportDep `json:"deps"`
}

type reportDep struct {
	DepName        string `json:"depName"`
	PackageName    string `json:"packageName"`
	Datasource     string `json:"datasource"`
	CurrentValue   string `json:"currentValue"`
	CurrentVersion string `json:"currentVersion"`
	DepType        string `json:"depType"`
	SkipReason     string `json:"skipReason"`
}

// repository returns the slug's entry, or the only entry when the report
// names one repository under another key (a rename mid-run).
func (r *report) repository(slug string) *repositoryReport {
	if r == nil {
		return nil
	}
	if rep, ok := r.Repositories[slug]; ok && rep != nil {
		return rep
	}
	if len(r.Repositories) == 1 {
		for _, rep := range r.Repositories {
			return rep
		}
	}
	return nil
}

// tuples is every upgrade of every branch the report lists, whatever
// its result: a branch held for Dependency Dashboard approval is listed
// with result needs-approval and no pull request, and its upgrades are
// a waiting update's (DESIGN-0009 § Waiting updates).
func (rep *repositoryReport) tuples() []UpdateTuple {
	byFile := make(map[string]string)
	for _, m := range rep.managers() {
		for _, pf := range rep.PackageFiles[m] {
			if _, seen := byFile[pf.PackageFile]; !seen {
				byFile[pf.PackageFile] = m
			}
		}
	}
	var out []UpdateTuple
	for i := range rep.Branches {
		b := &rep.Branches[i]
		pr := prNumber(b.PRNo)
		for j := range b.Upgrades {
			u := &b.Upgrades[j]
			out = append(out, UpdateTuple{
				BranchName:     b.BranchName,
				BranchResult:   b.Result,
				PRNumber:       pr,
				Manager:        byFile[u.PackageFile],
				Datasource:     u.Datasource,
				DepName:        u.DepName,
				PackageName:    u.PackageName,
				PackageFile:    u.PackageFile,
				UpdateType:     u.UpdateType,
				CurrentVersion: firstNonEmpty(u.CurrentVersion, u.CurrentValue),
				NewVersion:     firstNonEmpty(u.NewVersion, u.NewValue),
				CurrentValue:   u.CurrentValue,
				NewValue:       u.NewValue,
				CurrentDigest:  u.CurrentDigest,
				NewDigest:      u.NewDigest,
			})
		}
	}
	return out
}

// dependencies returns every packageFiles[].deps[] entry, by manager in
// sorted order, then file and dependency in report order.
func (rep *repositoryReport) dependencies() []Dependency {
	var out []Dependency
	for _, m := range rep.managers() {
		for _, pf := range rep.PackageFiles[m] {
			for i := range pf.Deps {
				d := &pf.Deps[i]
				out = append(out, Dependency{
					Manager:        m,
					PackageFile:    pf.PackageFile,
					DepName:        d.DepName,
					PackageName:    firstNonEmpty(d.PackageName, d.DepName),
					Datasource:     d.Datasource,
					CurrentValue:   d.CurrentValue,
					CurrentVersion: d.CurrentVersion,
					DepType:        d.DepType,
					SkipReason:     d.SkipReason,
				})
			}
		}
	}
	return out
}

// managers returns the packageFiles keys, sorted.
func (rep *repositoryReport) managers() []string {
	out := make([]string, 0, len(rep.PackageFiles))
	for m := range rep.PackageFiles {
		out = append(out, m)
	}
	slices.Sort(out)
	return out
}

func (rep *repositoryReport) problemList() []Problem {
	out := make([]Problem, 0, len(rep.Problems))
	for i := range rep.Problems {
		p := &rep.Problems[i]
		msg := firstNonEmpty(p.Msg, p.Message)
		// Say which request, so the stored problem is of use by itself.
		if he := p.hostError(); he != nil {
			msg += ": " + he.String()
		}
		out = append(out, Problem{Level: p.Level, Message: msg})
	}
	return out
}

// hostError is the last "Host error" problem's request, or nil.
func (rep *repositoryReport) hostError() *HostError {
	for i := len(rep.Problems) - 1; i >= 0; i-- {
		if he := rep.Problems[i].hostError(); he != nil {
			return he
		}
	}
	return nil
}
