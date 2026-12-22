// Package terraform summarises Terraform plans for infra-mcp. It reads the
// JSON form of a plan (`terraform show -json plan.tfplan`) and never runs
// Terraform itself.
//
// Security rule: the JSON plan contains every attribute value in plain text,
// including ones marked sensitive. This package returns attribute NAMES only,
// never values, so nothing sensitive can reach the model.
package terraform

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strings"

	tfjson "github.com/hashicorp/terraform-json"
)

// MaxPlanBytes caps how much of a plan file is read.
const MaxPlanBytes = 50 << 20 // 50 MiB

// Action is the simplified change type, ordered from most to least risky.
type Action string

// The actions a resource change can have.
const (
	ActionDelete  Action = "delete"
	ActionReplace Action = "replace"
	ActionUpdate  Action = "update"
	ActionCreate  Action = "create"
)

var actionRank = map[Action]int{ActionDelete: 0, ActionReplace: 1, ActionUpdate: 2, ActionCreate: 3}

// ResourceChange is one managed resource that the plan will change.
type ResourceChange struct {
	Address           string   `json:"address"`
	Action            Action   `json:"action"`
	ChangedAttributes []string `json:"changed_attributes,omitempty" jsonschema:"top-level attribute names that change (update and replace only); values are never returned"`
	ReplaceBecause    []string `json:"replace_because,omitempty" jsonschema:"attributes that force the replacement"`
	TouchesSensitive  bool     `json:"touches_sensitive" jsonschema:"true if a changed or destroyed attribute is marked sensitive"`
}

// Counts mirrors Terraform's own "Plan: X to add, Y to change, Z to destroy".
type Counts struct {
	Create  int `json:"create"`
	Update  int `json:"update"`
	Replace int `json:"replace"`
	Delete  int `json:"delete"`
	NoOp    int `json:"no_op"`
}

// Summary is the result of summarising a plan.
type Summary struct {
	TerraformVersion string           `json:"terraform_version"`
	Counts           Counts           `json:"counts"`
	Warnings         []string         `json:"warnings,omitempty" jsonschema:"things a reviewer must look at, destroys first"`
	Changes          []ResourceChange `json:"changes"`
}

// ReadPlanFile opens name inside root and parses it. os.Root refuses any
// path that escapes root, including via ".." or symlinks.
func ReadPlanFile(root *os.Root, name string) (*tfjson.Plan, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open plan: %w", err)
	}
	defer func() { _ = f.Close() }()

	b, err := io.ReadAll(io.LimitReader(f, MaxPlanBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read plan: %w", err)
	}
	if len(b) > MaxPlanBytes {
		return nil, fmt.Errorf("plan file is larger than %d MiB", MaxPlanBytes>>20)
	}
	return ParsePlan(b)
}

// ParsePlan parses and validates a JSON plan.
func ParsePlan(b []byte) (*tfjson.Plan, error) {
	var p tfjson.Plan
	if err := json.Unmarshal(b, &p); err != nil {
		var syn *json.SyntaxError
		if errors.As(err, &syn) {
			return nil, fmt.Errorf("not a JSON plan (create one with `terraform show -json plan.tfplan > plan.json`): %w", err)
		}
		return nil, fmt.Errorf("parse plan: %w", err)
	}
	if err := p.Validate(); err != nil {
		return nil, fmt.Errorf("invalid plan: %w", err)
	}
	return &p, nil
}

// Summarize turns a plan into a risk-ordered list of changes, capped at limit.
func Summarize(p *tfjson.Plan, limit int) Summary {
	s := Summary{TerraformVersion: p.TerraformVersion, Changes: []ResourceChange{}}
	var destroyed []string

	for _, rc := range p.ResourceChanges {
		// Data sources are reads, not changes to infrastructure.
		if rc.Mode != tfjson.ManagedResourceMode || rc.Change == nil {
			continue
		}
		a := rc.Change.Actions
		var c ResourceChange
		switch {
		case a.Replace():
			s.Counts.Replace++
			c = ResourceChange{Action: ActionReplace, ChangedAttributes: changedAttributes(rc.Change), ReplaceBecause: replacePaths(rc.Change.ReplacePaths)}
		case a.Delete():
			s.Counts.Delete++
			c = ResourceChange{Action: ActionDelete}
		case a.Update():
			s.Counts.Update++
			c = ResourceChange{Action: ActionUpdate, ChangedAttributes: changedAttributes(rc.Change)}
		case a.Create():
			s.Counts.Create++
			c = ResourceChange{Action: ActionCreate}
		default: // no-op, read, forget
			s.Counts.NoOp++
			continue
		}
		c.Address = rc.Address
		c.TouchesSensitive = touchesSensitive(rc.Change, c)
		if c.Action == ActionDelete || c.Action == ActionReplace {
			destroyed = append(destroyed, rc.Address)
		}
		s.Changes = append(s.Changes, c)
	}

	sort.SliceStable(s.Changes, func(i, j int) bool {
		if actionRank[s.Changes[i].Action] != actionRank[s.Changes[j].Action] {
			return actionRank[s.Changes[i].Action] < actionRank[s.Changes[j].Action]
		}
		return s.Changes[i].Address < s.Changes[j].Address
	})

	if len(destroyed) > 0 {
		sort.Strings(destroyed)
		s.Warnings = append(s.Warnings, fmt.Sprintf("%d resource(s) will be destroyed (deleted or replaced): %s",
			len(destroyed), strings.Join(destroyed, ", ")))
	}
	if p.Complete != nil && !*p.Complete {
		s.Warnings = append(s.Warnings, "plan is incomplete: Terraform deferred some changes, so another plan/apply will be needed")
	}
	if limit > 0 && len(s.Changes) > limit {
		s.Warnings = append(s.Warnings, fmt.Sprintf("showing %d of %d changes", limit, len(s.Changes)))
		s.Changes = s.Changes[:limit]
	}
	return s
}

// changedAttributes compares top-level attributes only. Trade-off: a change
// deep inside a nested block is reported as its top-level block name.
func changedAttributes(ch *tfjson.Change) []string {
	before, _ := ch.Before.(map[string]any)
	after, _ := ch.After.(map[string]any)
	unknown, _ := ch.AfterUnknown.(map[string]any)

	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	var out []string
	for k := range keys {
		if containsTrue(unknown[k]) || !reflect.DeepEqual(before[k], after[k]) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func touchesSensitive(ch *tfjson.Change, c ResourceChange) bool {
	bs, _ := ch.BeforeSensitive.(map[string]any)
	as, _ := ch.AfterSensitive.(map[string]any)
	switch c.Action {
	case ActionDelete:
		return containsTrue(ch.BeforeSensitive)
	case ActionCreate:
		return containsTrue(ch.AfterSensitive)
	}
	for _, k := range c.ChangedAttributes {
		if containsTrue(bs[k]) || containsTrue(as[k]) {
			return true
		}
	}
	return false
}

// containsTrue reports whether a sensitivity/unknown marker tree has any
// true leaf. Terraform uses true for "this whole value", and nested maps or
// lists of booleans for parts of it.
func containsTrue(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case map[string]any:
		for _, x := range t {
			if containsTrue(x) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if containsTrue(x) {
				return true
			}
		}
	}
	return false
}

// replacePaths turns [["prefix"], ["tags","env"]] into ["prefix", "tags.env"].
func replacePaths(paths []any) []string {
	var out []string
	for _, p := range paths {
		steps, ok := p.([]any)
		if !ok {
			continue
		}
		parts := make([]string, 0, len(steps))
		for _, s := range steps {
			parts = append(parts, fmt.Sprint(s))
		}
		out = append(out, strings.Join(parts, "."))
	}
	return out
}
