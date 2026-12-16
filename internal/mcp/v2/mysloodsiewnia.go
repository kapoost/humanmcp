package v2

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/mysloodsiewnia"
)

// bridgeWaitTimeout mirrors the v1 constant — v1↔v2 parity depends on both
// paths waiting the same amount before returning vault_timeout.
const bridgeWaitTimeout = 20 * time.Second

// unauthorizedText is what bridge tools return without any recognized token.
// IDENTICAL for owner-not-present AND friend-token-unknown/expired/malformed
// (wave 3 W4 + Z3). Same string as v1 so parity_test passes.
const unauthorizedText = "Unauthorized — mysloodsiewnia_* tools require Authorization: Bearer <edit token>, or a bootstrap_session SESSION_TOKEN (header or session_token argument)."

// sessionTokenID is the tokenID stamped on reads made with a bootstrap
// session token. The "~" keeps it out of the friend-token slug space, so a
// friend slug can never share its rate-limit bucket or its audit name.
const sessionTokenID = "~session"

// sessionRateLimitPerHour caps reads made with session tokens. Everyone
// holding the current poem code shares this one bucket.
const sessionRateLimitPerHour = 120

// notSharedText answers an owner or session caller when the server exposes
// no part of the vault (MYSLOODSIEWNIA_TYPES empty).
const notSharedText = `{"status":"not_shared","note":"No part of the vault is exposed through humanMCP."}`

// vaultCaller resolves who is asking and which doc_types they may read.
//
// Only cfg.VaultTypes is ever reachable from here, for every caller: the
// owner, a bootstrapped session, or a friend token, whose own scopes are
// narrowed to it. The rest of the vault stays local. The returned scopes
// are never empty — an empty list would read as "no filter" on the vault
// side, so it is refused here instead (friends get the anonymous text,
// keeping the W4 rule that nothing reveals a token's shape).
func vaultCaller(src Source, req *sdk.CallToolRequest) (tokenID string, scopes []string, denied string) {
	var hdr http.Header
	if req != nil && req.Extra != nil {
		hdr = req.Extra.Header
	}
	tokenID, friendScopes, ok := src.AuthorizeRequestByHeaders(hdr)
	if !ok {
		if !sessionActiveOrToken(src, req) {
			return "", nil, unauthorizedText
		}
		tokenID = sessionTokenID
	}
	var allowed []string
	if cfg := src.Config(); cfg != nil {
		allowed = cfg.VaultTypes
	}
	if tokenID == ownerSlug || tokenID == sessionTokenID {
		scopes = append([]string(nil), allowed...)
		if len(scopes) == 0 {
			return "", nil, notSharedText
		}
		return tokenID, scopes, ""
	}
	scopes = narrowScopes(config.VaultScopes(friendScopes), allowed)
	if len(scopes) == 0 {
		return "", nil, unauthorizedText
	}
	return tokenID, scopes, ""
}

// narrowScopes keeps the friend's vault scopes that the server exposes; a
// friend "*" means everything exposed, never more.
func narrowScopes(friend, allowed []string) []string {
	want := map[string]bool{}
	all := false
	for _, s := range friend {
		if s == "*" {
			all = true
		}
		want[s] = true
	}
	var out []string
	for _, t := range allowed {
		if all || want[t] {
			out = append(out, t)
		}
	}
	return out
}

// ownerSlug is the tokenID stamped on requests that carry the edit / agent /
// session token. Kept in sync with internal/mcp/friend_auth.go:ownerTokenID.
const ownerSlug = "owner"

// ── mysloodsiewnia_status ───────────────────────────────────────────────────

func registerMysloodsiewniaStatus(s *sdk.Server, src Source) {
	s.AddTool(&sdk.Tool{
		Name:        "mysloodsiewnia_status",
		Description: "Read-only liveness probe on kapoost's local vault (mysłoodsiewnia). Returns {status: online|degraded|offline, note, last_seen, disks, commit_sha, personas_updated_at, skills_updated_at}. note is one Polish sentence for the user: whether the Mac is offline (and since when) or an external disk with originals is detached — pass it on as is. Offline is a stable state — retry later, don't escalate. Requires the owner token, a friend token, or the SESSION_TOKEN from bootstrap_session (Bearer header or session_token argument).",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + sessionTokenSchemaProp + `}}`),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		tokenID, _, denied := vaultCaller(src, req)
		if denied == unauthorizedText {
			return errResult(denied), nil
		}
		if resp, allowed := enforceRateLimit(src, tokenID); !allowed {
			return textResult(resp), nil
		}
		snap := currentSnapshot(src)
		return textResult(renderBridgeStatus(snap)), nil
	})
}

// ── mysloodsiewnia_search ───────────────────────────────────────────────────

func registerMysloodsiewniaSearch(s *sdk.Server, src Source) {
	s.AddTool(&sdk.Tool{
		Name:        "mysloodsiewnia_search",
		Description: "Full-text search (BM25 over SQLite FTS5) on kapoost's local vault corpus. Results are short fragments; open a whole document with mysloodsiewnia_get(doc_slug). Only the doc_types kapoost exposes are searchable; the rest of the vault is not reachable through humanMCP. Requires the owner token, a friend token, or the SESSION_TOKEN from bootstrap_session (Bearer header or session_token argument). Returns {status, results:[{source, type, body, doc_slug, title, page, citation, text_source}], summary}. text_source \"index\" means the text was stitched from indexed fragments (OCR, possible seams) — check before quoting; \"file\" is the clean original. Limit 1-20, default 5, larger is clamped to 20. Vault offline ⇒ {status:offline}.",
		InputSchema: json.RawMessage(`{"type":"object","required":["query"],"properties":{"query":{"type":"string"},"limit":{"type":"integer"},"doc_type":{"type":"string"},"doc_slug":{"type":"string"},` + sessionTokenSchemaProp + `}}`),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		tokenID, scopes, denied := vaultCaller(src, req)
		if denied != "" {
			return errResult(denied), nil
		}
		var args struct {
			Query   string `json:"query"`
			Limit   int    `json:"limit,omitempty"`
			DocType string `json:"doc_type,omitempty"`
			DocSlug string `json:"doc_slug,omitempty"`
		}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errResult(`{"status":"invalid_args","error":"could not parse arguments"}`), nil
			}
		}
		if args.Query == "" {
			return errResult(`{"status":"invalid_args","error":"query is required"}`), nil
		}
		if resp, allowed := enforceRateLimit(src, tokenID); !allowed {
			return textResult(resp), nil
		}
		if resp, allowed := enforceScope(tokenID, scopes, args.DocType); !allowed {
			return textResult(resp), nil
		}
		if text, stop := gate(src); stop {
			return textResult(text), nil
		}
		// Too many is clamped to the cap, not dropped to the default:
		// limit=500 should give 20 results, not 5.
		if args.Limit <= 0 {
			args.Limit = 5
		} else if args.Limit > 20 {
			args.Limit = 20
		}
		return textResult(enqueueAndWait(src, mysloodsiewnia.OpSearch, args, tokenID, scopes)), nil
	})
}

// ── mysloodsiewnia_list ─────────────────────────────────────────────────────

func registerMysloodsiewniaList(s *sdk.Server, src Source) {
	s.AddTool(&sdk.Tool{
		Name:        "mysloodsiewnia_list",
		Description: "Enumerate vault documents without FTS — for browsing by type or paginating. Only the doc_types kapoost exposes are searchable; the rest of the vault is not reachable through humanMCP. Requires the owner token, a friend token, or the SESSION_TOKEN from bootstrap_session (Bearer header or session_token argument). Args: {doc_type?: one of the doc_types kapoost exposes (others answer out_of_scope with the allowed list), limit?: int 1-200 default 50, larger is clamped to 200, offset?: int default 0}. Returns [{slug, title, doc_type, created_at, chunk_count}]. Vault offline ⇒ {status:offline}.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"doc_type":{"type":"string"},"limit":{"type":"integer"},"offset":{"type":"integer"},` + sessionTokenSchemaProp + `}}`),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		tokenID, scopes, denied := vaultCaller(src, req)
		if denied != "" {
			return errResult(denied), nil
		}
		var args struct {
			DocType string `json:"doc_type,omitempty"`
			Limit   int    `json:"limit,omitempty"`
			Offset  int    `json:"offset,omitempty"`
		}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errResult(`{"status":"invalid_args","error":"could not parse arguments"}`), nil
			}
		}
		if args.Limit <= 0 {
			args.Limit = 50
		} else if args.Limit > 200 {
			args.Limit = 200
		}
		if args.Offset < 0 {
			return errResult(`{"status":"invalid_args","error":"offset must be >= 0"}`), nil
		}
		if resp, allowed := enforceRateLimit(src, tokenID); !allowed {
			return textResult(resp), nil
		}
		if resp, allowed := enforceScope(tokenID, scopes, args.DocType); !allowed {
			return textResult(resp), nil
		}
		if text, stop := gate(src); stop {
			return textResult(text), nil
		}
		return textResult(enqueueAndWait(src, mysloodsiewnia.OpList, args, tokenID, scopes)), nil
	})
}

// ── mysloodsiewnia_get ──────────────────────────────────────────────────────

func registerMysloodsiewniaGet(s *sdk.Server, src Source) {
	s.AddTool(&sdk.Tool{
		Name:        "mysloodsiewnia_get",
		Description: "Read one document from kapoost's vault in full, by slug (from mysloodsiewnia_search or _list). Returns {found, doc:{slug, title, doc_type, created_at, meta, text, offset, total_chars, next_offset, text_source, pages, has_file}}. Text comes in pages of max_chars (default 20000, max 200000); while next_offset is not null, call again with offset=next_offset to read on. text_source 'file' is the original; 'index' is rebuilt from indexed fragments and may repeat seams or carry OCR noise, with '— str. N —' page markers. Only exposed doc_types are readable; any other slug returns found:false. Requires the owner token, a friend token, or the SESSION_TOKEN from bootstrap_session (Bearer header or session_token argument). Vault offline ⇒ {status:offline}.",
		InputSchema: json.RawMessage(`{"type":"object","required":["doc_slug"],"properties":{"doc_slug":{"type":"string"},"offset":{"type":"integer","description":"Character offset to start from; use next_offset from the previous call."},"max_chars":{"type":"integer","description":"Characters to return, 1-200000; default 20000."},` + sessionTokenSchemaProp + `}}`),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		tokenID, scopes, denied := vaultCaller(src, req)
		if denied != "" {
			return errResult(denied), nil
		}
		var args struct {
			DocSlug  string `json:"doc_slug"`
			Offset   int    `json:"offset,omitempty"`
			MaxChars int    `json:"max_chars,omitempty"`
		}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errResult(`{"status":"invalid_args","error":"could not parse arguments"}`), nil
			}
		}
		if args.DocSlug == "" {
			return errResult(`{"status":"invalid_args","error":"doc_slug is required"}`), nil
		}
		if args.Offset < 0 {
			return errResult(`{"status":"invalid_args","error":"offset must be >= 0"}`), nil
		}
		if args.MaxChars < 0 {
			return errResult(`{"status":"invalid_args","error":"max_chars must be >= 0 (0 = vault default)"}`), nil
		}
		if args.MaxChars > 200000 {
			args.MaxChars = 0 // vault default
		}
		if resp, allowed := enforceRateLimit(src, tokenID); !allowed {
			return textResult(resp), nil
		}
		// _get has no doc_type in args — scope enforcement is deferred to
		// the vault SQL layer, which filters by scope + access before
		// returning the row (out-of-scope / private ⇒ not_found).
		if text, stop := gate(src); stop {
			return textResult(text), nil
		}
		return textResult(enqueueAndWait(src, mysloodsiewnia.OpGet, args, tokenID, scopes)), nil
	})
}

// ── mysloodsiewnia_write (wave 2) ───────────────────────────────────────────

// writeBodyCap mirrors the v1 constant — 100 KiB Fly-side, same limit
// enforced by the vault worker (belt+suspenders per ADR-0001 D5).
const writeBodyCap = 100 * 1024

// registerMysloodsiewniaWrite exposes owner-only ingest. Friend tokens with
// valid auth get {status:write_denied,reason:owner_only} — distinct from the
// anonymous Unauthorized text on purpose (see ADR-0001 Wave 2 addendum).
func registerMysloodsiewniaWrite(s *sdk.Server, src Source) {
	s.AddTool(&sdk.Tool{
		Name:        "mysloodsiewnia_write",
		Description: "Ingest a new document into kapoost's vault (wave 2). OWNER-ONLY — friend tokens receive {status:write_denied,reason:owner_only}. Args: {doc_type (required), title (required), body (required, ≤100 KiB), source_path?, meta?}. Requires Authorization: Bearer <owner edit token>; a bootstrap_session SESSION_TOKEN is not enough. Server-side vault auto-tags via:humanmcp-bridge; op_id is dedup key (idempotent retries safe). Delete is permanently unavailable. Envelopes: {status:online, op_id, result:{slug, created_at}}, {status:invalid_args}, {status:payload_too_large, limit, got}, {status:offline}, {status:vault_timeout}, {status:vault_error, error}.",
		InputSchema: json.RawMessage(`{"type":"object","required":["doc_type","title","body"],"properties":{"doc_type":{"type":"string"},"title":{"type":"string"},"body":{"type":"string"},"source_path":{"type":"string"},"meta":{"type":"object"}}}`),
	}, func(_ context.Context, req *sdk.CallToolRequest) (*sdk.CallToolResult, error) {
		tokenID, _, ok := src.AuthorizeRequestByHeaders(req.Extra.Header)
		if !ok {
			return errResult(unauthorizedText), nil
		}
		if tokenID != ownerSlug {
			return textResult(`{"status":"write_denied","reason":"owner_only"}`), nil
		}
		var args struct {
			DocType    string          `json:"doc_type"`
			Title      string          `json:"title"`
			Body       string          `json:"body"`
			SourcePath string          `json:"source_path,omitempty"`
			Meta       json.RawMessage `json:"meta,omitempty"`
		}
		if len(req.Params.Arguments) > 0 {
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return errResult(`{"status":"invalid_args","error":"could not parse arguments"}`), nil
			}
		}
		switch {
		case args.DocType == "":
			return errResult(`{"status":"invalid_args","error":"doc_type is required"}`), nil
		case args.Title == "":
			return errResult(`{"status":"invalid_args","error":"title is required"}`), nil
		case args.Body == "":
			return errResult(`{"status":"invalid_args","error":"body is required"}`), nil
		}
		if len(args.Body) > writeBodyCap {
			return textResult(fmt.Sprintf(`{"status":"payload_too_large","limit":%d,"got":%d}`, writeBodyCap, len(args.Body))), nil
		}
		if text, stop := gate(src); stop {
			return textResult(text), nil
		}
		return textResult(enqueueAndWait(src, mysloodsiewnia.OpWrite, args, ownerSlug, nil)), nil
	})
}

// ── shared helpers (mirror internal/mcp/mysloodsiewnia_tools.go) ─────────────

func currentSnapshot(src Source) mysloodsiewnia.Snapshot {
	l := src.Liveness()
	if l == nil {
		return mysloodsiewnia.Snapshot{Status: mysloodsiewnia.StatusUnreachable}
	}
	return l.Get()
}

func gate(src Source) (text string, stop bool) {
	snap := currentSnapshot(src)
	if snap.Status == mysloodsiewnia.StatusOnline {
		return "", false
	}
	return renderBridgeStatus(snap), true
}

// enforceRateLimit returns (responseBody, allowed). Owner bypasses. On deny
// the body shape is inline (no indent) `{"status":"rate_limited","retry_after":N}`
// — pinned by wave3_rate_limit_per_token.yaml (asserts without space after
// colon). See ADR-0001 Prerequisite + Z4.
func enforceRateLimit(src Source, tokenID string) (string, bool) {
	if tokenID == "" || tokenID == ownerSlug {
		return "", true
	}
	limit := 30 // Z4 fallback
	if tokenID == sessionTokenID {
		limit = sessionRateLimitPerHour
	} else if cfg := src.Config(); cfg != nil {
		if spec, exists := cfg.FriendTokens[tokenID]; exists && spec != nil && spec.RateLimitPerHour > 0 {
			limit = spec.RateLimitPerHour
		}
	}
	allow, retry := src.CheckFriendTokenRateLimit(tokenID, limit)
	if !allow {
		return fmt.Sprintf(`{"status":"rate_limited","retry_after":%d}`, retry), false
	}
	return "", true
}

// enforceScope returns (responseBody, allowed). It applies to every caller,
// the owner included: scopes always come from vaultCaller. Empty
// docType means the caller didn't filter — the vault will apply the scope
// filter on its side (SELECT ... WHERE doc_type IN (Scopes...)). Only an
// explicit out-of-scope doc_type argument short-circuits here.
//
// Body shape is JSON-indented `{"status": "out_of_scope","allowed": [...]}`
// — pinned by wave3_scoped_out_of_scope_403.yaml (asserts WITH space after
// colon). Deliberately asymmetric with access:private (silent skip on vault
// side) — see ADR-0001 W3/Z2 pinned invariant. Do NOT unify.
func enforceScope(tokenID string, scopes []string, docType string) (string, bool) {
	if docType == "" {
		return "", true
	}
	for _, s := range scopes {
		if s == docType || s == "*" {
			return "", true
		}
	}
	body := map[string]any{
		"status":  "out_of_scope",
		"allowed": scopes,
	}
	b, _ := json.MarshalIndent(body, "", "  ")
	return string(b), false
}

func renderBridgeStatus(snap mysloodsiewnia.Snapshot) string {
	out := map[string]any{
		"status":    string(snap.Status),
		"last_seen": formatBridgeTime(snap.LastSeen),
	}
	if snap.Status == mysloodsiewnia.StatusDegraded {
		out["reason"] = snap.DegradedReason
	}
	// note: one sentence for the agent to pass on to its user as is.
	out["note"] = snap.Availability(time.Now())
	if len(snap.Disks) > 0 {
		out["disks"] = snap.Disks
	}
	if snap.CommitSHA != "" {
		out["commit_sha"] = snap.CommitSHA
	}
	if !snap.PersonasUpdatedAt.IsZero() {
		out["personas_updated_at"] = snap.PersonasUpdatedAt.UTC().Format(time.RFC3339)
	}
	if !snap.SkillsUpdatedAt.IsZero() {
		out["skills_updated_at"] = snap.SkillsUpdatedAt.UTC().Format(time.RFC3339)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b)
}

func formatBridgeTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.UTC().Format(time.RFC3339)
}

// enqueueAndWait — tokenID + scopes propagate to the vault via the queue
// wire form. Owner path (tokenID=="" or "owner") uses the wave-1 unscoped
// Enqueue; friend path uses EnqueueScoped so the vault worker applies the
// SQL filter + writes the transactional audit row.
func enqueueAndWait(src Source, kind mysloodsiewnia.OpKind, args any, tokenID string, scopes []string) string {
	q := src.BridgeQueue()
	if q == nil {
		return `{"status":"internal_error","error":"bridge queue not configured"}`
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return `{"status":"internal_error","error":"failed to marshal args"}`
	}
	// Reads always travel scoped, the owner's too, so the vault applies its
	// SQL filter and audit row; only the owner's write goes unscoped (the
	// vault refuses scoped writes).
	var op *mysloodsiewnia.Op
	if kind == mysloodsiewnia.OpWrite {
		op = q.Enqueue(kind, raw)
	} else {
		op = q.EnqueueScoped(kind, raw, tokenID, scopes)
	}
	completed, ok := q.WaitFor(op.ID, bridgeWaitTimeout)
	if !ok {
		out, _ := json.MarshalIndent(map[string]any{
			"status": "vault_timeout",
			"op_id":  op.ID,
			"note":   "Vault didn't complete the op within the wait window; retry safely.",
		}, "", "  ")
		return string(out)
	}
	if completed.State == mysloodsiewnia.OpFailed {
		out, _ := json.MarshalIndent(map[string]any{
			"status": "vault_error",
			"op_id":  completed.ID,
			"error":  completed.Err,
		}, "", "  ")
		return string(out)
	}
	if len(completed.Result) == 0 {
		return `{"status":"applied","result":null}`
	}
	envelope := map[string]any{"status": "online", "op_id": completed.ID, "result": json.RawMessage(completed.Result)}
	b, _ := json.MarshalIndent(envelope, "", "  ")
	return string(b)
}
