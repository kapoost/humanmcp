// Package v2 is the humanMCP tool dispatch layer built on the official
// go-sdk (protocolVersion 2026-07-28, stateless Streamable HTTP). It is
// the ONLY MCP mount — the legacy custom JSON-RPC handler was removed
// in Tier C.d. The "v2" name is preserved to keep import paths stable;
// there is no v1 to distinguish it from anymore.
//
// State (personas, skills, stores, session/session-token, rate limits,
// mysłoodsiewnia bridge) lives on *mcp.Backend and is reached via the
// Source interface below so tests can substitute a mock without spinning
// up the full backend.
package v2

import (
	"net/http"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/content"
	"github.com/kapoost/humanmcp-go/internal/mcp"
	"github.com/kapoost/humanmcp-go/internal/mysloodsiewnia"
	"unicode/utf8"
)

// Source is what v2 needs from the shared Backend. Kept as an interface
// (not a concrete *mcp.Backend) so v2 stays test-friendly — parity_test's
// successor can substitute a lightweight mock.
type Source interface {
	LoadPersonas() []mcp.Persona
	LoadSkills() []mcp.Skill
	Config() *config.Config
	Store() *content.Store
	StatStore() *content.StatStore
	ProvenanceStore() *content.ProvenanceStore
	CollectionStore() *content.CollectionStore
	BlobStore() *content.BlobStore
	MsgStore() *content.MessageStore
	MemoryStore() *content.MemoryStore
	IsSessionActiveByHeaders(http.Header) bool
	IsOwnerRequestByHeaders(http.Header) bool
	// AuthorizeRequestByHeaders is the wave-3 sharing / friend-tokens
	// gateway. Returns (tokenID, grantedScopes, ok). tokenID=="owner"
	// bypasses scope + rate-limit checks. tokenID=="" && ok==false
	// covers every failure mode (unknown, malformed, expired) with the
	// same shape so nothing about the friend-token set leaks. See
	// docs/adr/0001-mysloodsiewnia-bridge.md sekcja "Wave 3" W4/Z3.
	AuthorizeRequestByHeaders(http.Header) (string, []string, bool)
	CheckFriendTokenRateLimit(tokenID string, limitPerHour int) (bool, int)
	ValidateSessionCode(string) bool
	ClientIPFromHeaders(http.Header) string
	CheckBootstrapRateLimit(string) bool

	// rituals + dialogue
	QuestionStore() *content.QuestionStore
	RitualStore() *content.RitualStore
	PersonaJournalStore() *content.PersonaJournalStore
	LLMAvailable() bool
	CheckAskHumanRateLimit(string) bool
	CheckFetchAnswerRateLimit(string) bool
	CheckNaradaRateLimit(string) bool
	CheckNaradaFetchRateLimit(string) bool
	CreateNaradaJob(context, from string, explicitPersonas []string) (content.RitualJob, []string, error)
	BuildNaradaPack(context string, explicitPersonas []string) (content.NaradaPack, error)
	WriteReflection(naradaID, personaSlug, errorContext string) (string, error)
	SynthesisePersonaPatternsBySlug(slug string) (content.PersonaPatterns, int, error)

	// mysłoodsiewnia bridge. Both may be nil if the bridge is disabled —
	// tools handle that as StatusUnreachable, not as a panic.
	Liveness() *mysloodsiewnia.Liveness
	BridgeQueue() *mysloodsiewnia.Queue
}

// New wires an SDK server + StreamableHTTPHandler for path-based mounting.
// Stateless: true is mandatory for 2026-07-28 per the SDK v1.7.0 release notes.
func New(cfg *config.Config, src Source) http.Handler {
	// Bake the initialize instructions block once at server construction.
	// SDK exposes it via ServerOptions.Instructions → surfaces in the
	// InitializeResult response, matching v1's `handleInitialize` behavior.
	// Counts snapshot here; drift-vs-v1 is negligible (only new deploys
	// change tool/persona/skill totals).
	instructions := mcp.RenderServerInstructions(
		cfg.Domain,
		len(ToolNames()),
		len(src.LoadPersonas()),
		len(src.LoadSkills()),
	)
	server := sdk.NewServer(&sdk.Implementation{
		Name:    "humanMCP — kapoost",
		Version: "0.2.0-dev",
	}, &sdk.ServerOptions{Instructions: instructions})
	server.AddReceivingMiddleware(annotateTools)

	// discovery
	registerAboutHumanmcp(server, cfg)
	registerGetAuthorProfile(server, src)
	registerSearchContent(server, src)
	registerListContent(server, src)
	registerListPersonas(server, src)
	registerListSkills(server, src)

	// content reads
	registerReadContent(server, src)
	registerVerifyContent(server, src)
	registerGetCertificate(server, src)

	// provenance
	registerListProvenance(server, src)
	registerReadProvenance(server, src)

	// collections
	registerListCollection(server, src)
	registerReadCollectionItem(server, src)

	// blobs
	registerListBlobs(server, src)
	registerReadBlob(server, src)

	// skill groups
	registerListSkillGroups(server, src)
	registerLoadSkillGroup(server, src)
	registerSuggestSkills(server, src)

	// feedback
	registerLeaveComment(server, src)
	registerLeaveMessage(server, src)

	// access
	registerRequestAccess(server, src)
	registerSubmitAnswer(server, src)
	registerRequestLicense(server, src)

	// memory
	registerRemember(server, src)
	registerRecall(server, src)

	// editing (owner-only)
	registerUpsertSkill(server, src)
	registerDeleteSkill(server, src)

	// team
	registerBootstrapSession(server, src)
	registerGetPersona(server, src)
	registerGetSkill(server, src)

	// dialogue
	registerAskHuman(server, src)
	registerFetchAnswer(server, src)

	// rituals
	registerRunNarada(server, src)
	registerPrepareNarada(server, src)
	registerFetchNaradaResult(server, src)
	registerGetPersonaJournal(server, src)
	registerRecordPersonaReflection(server, src)
	registerSynthesisePersonaPatterns(server, src)

	// mysłoodsiewnia bridge (read wave 1 + 1.5, write wave 2)
	registerMysloodsiewniaStatus(server, src)
	registerMysloodsiewniaSearch(server, src)
	registerMysloodsiewniaGet(server, src)
	registerMysloodsiewniaList(server, src)
	registerMysloodsiewniaWrite(server, src)

	// kręgi — password-only bundles for friends
	registerOpenKrag(server, src)

	return sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server {
		return server
	}, &sdk.StreamableHTTPOptions{Stateless: true})
}

// clip cuts s to at most max bytes without splitting a rune. Every tool that
// bounds a caller-supplied string used to byte-slice it, which is correct only
// while the cut lands on ASCII. These fields are routinely Polish: a 4000-byte
// cut inside "ą" leaves invalid UTF-8 that reaches the persona's USER block —
// and the agent reading it — as U+FFFD.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

func textResult(text string) *sdk.CallToolResult {
	return &sdk.CallToolResult{
		Content: []sdk.Content{&sdk.TextContent{Text: text}},
	}
}

// errResult is textResult marked isError: the call reached the tool and the
// tool refused it (missing argument, unknown slug, no permission). One shape
// for every such refusal — a protocol error is reserved for the transport.
func errResult(text string) *sdk.CallToolResult {
	r := textResult(text)
	r.IsError = true
	return r
}

// toolError is errResult with a short machine-readable code in front.
func toolError(code, msg string) *sdk.CallToolResult {
	return errResult(code + ": " + msg)
}
