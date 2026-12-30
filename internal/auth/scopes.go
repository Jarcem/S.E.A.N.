package auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// ScopeSet is the api_key.scopes whitelist: a list of tool names
// ("search_knowledge"), "resource:action" pairs ("knowledge:read"), action
// verbs ("read") or "*". Empty / nil / ["*"] means unrestricted: only Casbin
// constrains the call. A non-empty whitelist can only narrow, never widen,
// the Casbin decision (permission model design §5.5).
type ScopeSet []string

// ParseScopes parses the raw api_key.scopes JSON. JSON null, an empty byte
// slice and [] all yield an unrestricted scope set.
func ParseScopes(raw []byte) (ScopeSet, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	// Decode element-wise so that non-string members such as null or numbers
	// are rejected instead of being silently coerced to "".
	var elements []json.RawMessage
	if err := json.Unmarshal(trimmed, &elements); err != nil {
		return nil, fmt.Errorf("auth: parse scopes: %w", err)
	}
	items := make([]string, 0, len(elements))
	for _, element := range elements {
		element = bytes.TrimSpace(element)
		if len(element) == 0 || element[0] != '"' {
			return nil, fmt.Errorf("auth: parse scopes: every entry must be a string")
		}
		var item string
		if err := json.Unmarshal(element, &item); err != nil {
			return nil, fmt.Errorf("auth: parse scopes: %w", err)
		}
		items = append(items, item)
	}
	return NewScopeSet(items), nil
}

// NewScopeSet normalizes a scope list: entries are trimmed, empty entries are
// dropped, duplicates are removed and the input slice is copied.
func NewScopeSet(scopes []string) ScopeSet {
	var out ScopeSet
	seen := make(map[string]struct{}, len(scopes))
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// Unrestricted reports whether the whitelist imposes no extra restriction: it
// is empty or contains "*".
func (s ScopeSet) Unrestricted() bool {
	if len(s) == 0 {
		return true
	}
	for _, entry := range s {
		if strings.TrimSpace(entry) == "*" {
			return true
		}
	}
	return false
}

// ScopeRequest describes the operation being checked against a scope
// whitelist. Tool and Action are usually both supplied; Resource is the
// resource type ("knowledge", "code_repo", ...). Missing pieces are inferred
// from the tool where possible (see LookupTool).
type ScopeRequest struct {
	Tool     string
	Action   string
	Resource string
}

// Allows reports whether the scope whitelist permits req. An unrestricted
// whitelist always allows. Matching rules, for any entry other than "*":
//
//   - entry == req.Tool (exact tool name);
//   - entry == req.Action (bare action verb);
//   - entry == "<resource>:<action>" with a matching action, where the left
//     side matches req.Resource (or req.Tool), and "*" is accepted as action;
//   - entry is a known tool name whose canonical action equals req.Action,
//     provided no different tool was requested.
//
// Known tool entries are additionally bound to the tool's canonical resource
// type (see LookupTool): a code-repo tool entry such as "search_code" or
// "get_code_context" never satisfies a knowledge request, even when Tool is
// empty and only Action and Resource are supplied, and vice versa. When the
// request names a resource ("knowledge", "code_repo", ...) it must match the
// entry's resource; an empty or "*" resource places no resource constraint.
//
// search_feedback is a special case for backwards compatibility: it is now
// authorized by the independent feedback action, but keys created before the
// split carry only "search" or "knowledge:search" in their scope whitelist.
// Those two legacy entries (and only those) still allow search_feedback; they
// do not allow feedback on other resources and feedback entries never grant
// search. New keys can use "feedback", "knowledge:feedback", the
// "search_feedback" tool name, or "knowledge:*".
//
// The legacy feedback alias is limited to requests for the feedback action on
// the knowledge resource (tool "" or "search_feedback", resource "" or
// "knowledge"). It therefore leaves search_knowledge, search_code and every
// other tool's scope behavior unchanged.
//
// When only an action is checked (Tool and Resource empty), "knowledge:read"
// matches action "read".
func (s ScopeSet) Allows(req ScopeRequest) bool {
	if s.Unrestricted() {
		return true
	}
	tool := strings.TrimSpace(req.Tool)
	action := strings.TrimSpace(req.Action)
	resource := strings.TrimSpace(req.Resource)
	if tool != "" {
		if spec, ok := LookupTool(tool); ok {
			if action == "" {
				action = spec.Action
			}
			if resource == "" {
				resource = spec.Resource
			}
		}
	}
	// Legacy compatibility: before feedback became an independent action,
	// search_feedback was authorized by the search action. Limit the alias to
	// feedback on knowledge so it never grants search or code-repo tools.
	legacyFeedbackCompat := action == ActionFeedback &&
		(tool == "" || tool == "search_feedback") &&
		(resource == "" || resource == ResourceKnowledge)
	for _, raw := range s {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if legacyFeedbackCompat && (entry == ActionSearch || entry == ResourceKnowledge+":"+ActionSearch) {
			return true
		}
		if tool != "" && entry == tool {
			// A known tool entry is bound to its canonical resource type, so it
			// must not satisfy a request that explicitly names a different
			// resource (e.g. "get_code_context" for knowledge). Unknown tools
			// have no resource mapping and match by exact tool name.
			if spec, ok := LookupTool(tool); !ok || resourceCompatible(spec.Resource, resource) {
				return true
			}
		}
		if left, right, ok := strings.Cut(entry, ":"); ok {
			if left == "" || right == "" {
				continue
			}
			if right != "*" && (action == "" || right != action) {
				continue
			}
			if resource != "" && left == resource {
				return true
			}
			if tool != "" && left == tool {
				// "<tool>:<action>" entries are likewise bound to the tool's
				// canonical resource type when one is known.
				if spec, ok := LookupTool(tool); !ok || resourceCompatible(spec.Resource, resource) {
					return true
				}
			}
			if resource == "" && tool == "" {
				return true
			}
			continue
		}
		if action != "" && entry == action {
			return true
		}
		if action != "" {
			if spec, ok := LookupTool(entry); ok && spec.Action == action {
				if (tool == "" || tool == entry) && resourceCompatible(spec.Resource, resource) {
					return true
				}
			}
		}
	}
	return false
}

// resourceCompatible reports whether a known tool's canonical resource type is
// compatible with a requested resource. An empty or wildcard requested
// resource places no resource-type constraint.
func resourceCompatible(toolResource, requested string) bool {
	return requested == "" || requested == ResourceWildcard || toolResource == requested
}

// AllowsAction reports whether the whitelist permits a canonical action when
// only the action is known. Tool entries are resolved through LookupTool.
func (s ScopeSet) AllowsAction(action string) bool {
	return s.Allows(ScopeRequest{Action: action})
}

// AllowsTool reports whether the whitelist permits invoking tool. The
// canonical action and resource type are inferred from the tool when known.
func (s ScopeSet) AllowsTool(tool string) bool {
	return s.Allows(ScopeRequest{Tool: tool})
}

// ScopeAllows is the slice-based convenience form of ScopeSet.Allows.
func ScopeAllows(scopes []string, req ScopeRequest) bool {
	return ScopeSet(scopes).Allows(req)
}

// ToolSpec is the canonical action and resource type a named tool operates on.
type ToolSpec struct {
	Action   string
	Resource string
}

// toolSpecs maps the tool / internal-interface names listed in the permission
// model design §4.1 (and the MCP contract) to their canonical action and
// resource type. M2 workflow tools without a documented action mapping are
// intentionally absent; callers can still pass an explicit action to Allows.
var toolSpecs = map[string]ToolSpec{
	"search_knowledge":         {Action: ActionSearch, Resource: ResourceKnowledge},
	"search_feedback":          {Action: ActionFeedback, Resource: ResourceKnowledge},
	"search_code":              {Action: ActionSearch, Resource: ResourceCodeRepo},
	"get_knowledge":            {Action: ActionRead, Resource: ResourceKnowledge},
	"get_evidence":             {Action: ActionRead, Resource: ResourceKnowledge},
	"get_knowledge_lineage":    {Action: ActionRead, Resource: ResourceKnowledge},
	"get_code_context":         {Action: ActionRead, Resource: ResourceCodeRepo},
	"propose_knowledge":        {Action: ActionPropose, Resource: ResourceKnowledge},
	"correct_knowledge":        {Action: ActionPropose, Resource: ResourceKnowledge},
	"submit_distillation_task": {Action: ActionPropose, Resource: ResourceKnowledge},
	"submit_turn_conclusion":   {Action: ActionPropose, Resource: ResourceKnowledge},
	"commit_knowledge":         {Action: ActionPublish, Resource: ResourceKnowledge},
	"expire_knowledge":         {Action: ActionPublish, Resource: ResourceKnowledge},
	"request_decision":         {Action: ActionApprove, Resource: ResourceKnowledge},
	"resolve_decision":         {Action: ActionApprove, Resource: ResourceKnowledge},
}

// LookupTool returns the canonical action and resource type for a named tool.
func LookupTool(tool string) (ToolSpec, bool) {
	spec, ok := toolSpecs[strings.TrimSpace(tool)]
	return spec, ok
}

// ToolAction returns the canonical action for a named tool, if known.
func ToolAction(tool string) (string, bool) {
	spec, ok := LookupTool(tool)
	if !ok {
		return "", false
	}
	return spec.Action, true
}
