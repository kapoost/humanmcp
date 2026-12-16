package v2

import (
	"context"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolKind says what a tool does to the server's state, so clients can tell
// a read from a write before asking the user for consent. Without hints the
// MCP spec makes every tool a potentially destructive write.
type toolKind int

const (
	kindRead        toolKind = iota // changes nothing
	kindAdd                         // adds a record; never overwrites or removes
	kindDestructive                 // overwrites or deletes
)

// toolKinds covers every name in ToolNames(); TestEveryToolHasAnnotation
// keeps the two in step.
var toolKinds = map[string]toolKind{
	"about_humanmcp":       kindRead,
	"get_author_profile":   kindRead,
	"search_content":       kindRead,
	"list_content":         kindRead,
	"list_personas":        kindRead,
	"list_skills":          kindRead,
	"read_content":         kindRead,
	"verify_content":       kindRead,
	"get_certificate":      kindRead,
	"list_provenance":      kindRead,
	"read_provenance":      kindRead,
	"list_collection":      kindRead,
	"read_collection_item": kindRead,
	"list_blobs":           kindRead,
	"read_blob":            kindRead,
	"list_skill_groups":    kindRead,
	"load_skill_group":     kindRead,
	"suggest_skills":       kindRead,
	"bootstrap_session":    kindRead,
	"get_persona":          kindRead,
	"get_skill":            kindRead,
	"fetch_answer":         kindRead,
	"recall":               kindRead,
	"prepare_narada":       kindRead,
	"fetch_narada_result":  kindRead,
	"get_persona_journal":  kindRead,
	"open_krag":            kindRead,

	"mysloodsiewnia_status": kindRead,
	"mysloodsiewnia_search": kindRead,
	"mysloodsiewnia_get":    kindRead,
	"mysloodsiewnia_list":   kindRead,

	"leave_comment":               kindAdd,
	"leave_message":               kindAdd,
	"request_access":              kindAdd,
	"submit_answer":               kindAdd,
	"request_license":             kindAdd,
	"remember":                    kindAdd,
	"ask_human":                   kindAdd,
	"run_narada":                  kindAdd,
	"record_persona_reflection":   kindAdd,
	"synthesise_persona_patterns": kindAdd,
	"mysloodsiewnia_write":        kindAdd, // no delete exists; idempotent on op_id

	"upsert_skill": kindDestructive, // overwrites an existing body
	"delete_skill": kindDestructive,
}

// idempotentTools repeat safely with the same arguments.
var idempotentTools = map[string]bool{
	"mysloodsiewnia_write": true,
	"upsert_skill":         true,
	"delete_skill":         true,
}

func annotationsFor(name string) *sdk.ToolAnnotations {
	kind, ok := toolKinds[name]
	if !ok {
		return nil
	}
	closed := false
	a := &sdk.ToolAnnotations{OpenWorldHint: &closed}
	switch kind {
	case kindRead:
		a.ReadOnlyHint = true
	case kindAdd:
		no := false
		a.DestructiveHint = &no
		a.IdempotentHint = idempotentTools[name]
	case kindDestructive:
		yes := true
		a.DestructiveHint = &yes
		a.IdempotentHint = idempotentTools[name]
	}
	return a
}

// annotateTools fills in hints on tools/list. Applied as middleware rather
// than in each AddTool so the classification lives in one table.
func annotateTools(next sdk.MethodHandler) sdk.MethodHandler {
	return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
		res, err := next(ctx, method, req)
		if err != nil || method != "tools/list" {
			return res, err
		}
		list, ok := res.(*sdk.ListToolsResult)
		if !ok {
			return res, err
		}
		out := make([]*sdk.Tool, len(list.Tools))
		for i, t := range list.Tools {
			c := *t
			if c.Annotations == nil {
				c.Annotations = annotationsFor(c.Name)
			}
			out[i] = &c
		}
		cp := *list
		cp.Tools = out
		return &cp, nil
	}
}
