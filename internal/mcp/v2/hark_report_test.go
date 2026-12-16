package v2_test

// Testy z raportu agenta Hark (2026-12-16): briefing dla gości oddawał
// ścieżki i infrastrukturę, narzędzia nie miały podpowiedzi read-only,
// a limit wyszukiwania ponad 20 spadał do 5.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v2 "github.com/kapoost/humanmcp-go/internal/mcp/v2"
)

const (
	opsMarker    = "OPS-SECRET-PATH /Users/someone/infra"
	teamMarker   = "TEAM-SKILL-BODY-MARKER"
	personaMark  = "gate witness body"
	ownerSkill   = `{"slug":"deploy-ops","category":"tech","title":"Deploy ops","body":"` + opsMarker + `","tags":["owner-only"]}`
	privateSkill = `{"slug":"operational-safety-private","category":"safety","title":"Safety private","body":"` + opsMarker + ` incident"}`
	teamSkill    = `{"slug":"go-stack","category":"tech","title":"Go stack","body":"` + teamMarker + `"}`
)

func harkFixture(t *testing.T) http.Handler {
	t.Helper()
	h, cfg := gateFixture(t)
	cfg.VaultTypes = []string{"literatura"}
	for name, body := range map[string]string{
		"deploy-ops.json":                 ownerSkill,
		"operational-safety-private.json": privateSkill,
		"go-stack.json":                   teamSkill,
	} {
		if err := os.WriteFile(filepath.Join(cfg.ContentDir, "skills", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func TestGuestBriefingIsAnIndexWithoutOperationalDetail(t *testing.T) {
	h := harkFixture(t)
	out := callV2Tool(t, h, "bootstrap_session", map[string]any{"code": "gate fixture wiersz"}, nil)
	if !strings.Contains(out, "SESSION_TOKEN:") {
		t.Fatalf("bootstrap nie wydał tokenu: %.300s", out)
	}
	if !strings.Contains(out, "SESSION_TOKEN_EXPIRES_AT:") {
		t.Error("briefing nie mówi, kiedy wygasa token sesji")
	}
	for _, leak := range []string{opsMarker, "deploy-ops", "security find-generic-password", teamMarker} {
		if strings.Contains(out, leak) {
			t.Errorf("briefing gościa zawiera %q", leak)
		}
	}
	if !strings.Contains(out, "go-stack") {
		t.Error("briefing gościa nie wymienia zwykłego skilla w spisie")
	}
	if strings.Contains(strings.ToLower(out), personaMark) {
		t.Error("briefing gościa zawiera pełny prompt persony zamiast spisu")
	}
}

func TestOwnerBriefingKeepsEverything(t *testing.T) {
	h := harkFixture(t)
	out := callV2Tool(t, h, "bootstrap_session", map[string]any{"code": "gate fixture wiersz"},
		map[string]string{"Authorization": "Bearer testtoken"})
	for _, want := range []string{opsMarker, teamMarker} {
		if !strings.Contains(out, want) {
			t.Errorf("briefing właściciela nie zawiera %q", want)
		}
	}
}

// Skille operacyjne znikają z briefingu, ale własne sesje kapoosta (kod
// sesji, bez tokenu właściciela) muszą je dalej dostać przez get_skill —
// inaczej /dobranoc przestaje działać.
func TestOwnerOnlySkillStaysReachableByName(t *testing.T) {
	h := harkFixture(t)
	boot := callV2Tool(t, h, "bootstrap_session", map[string]any{"code": "gate fixture wiersz"}, nil)
	line := strings.SplitN(boot, "\n", 2)[0]
	token := strings.TrimSpace(strings.TrimPrefix(line, "SESSION_TOKEN:"))
	if token == "" || token == line {
		t.Fatalf("brak tokenu sesji: %q", line)
	}
	if !strings.Contains(boot, "get_skill(slug=operational-safety-private)") {
		t.Error("briefing gościa nie wskazuje, skąd wziąć operational-safety-private")
	}
	for _, slug := range []string{"deploy-ops", "operational-safety-private"} {
		if got := callV2Tool(t, h, "get_skill", map[string]any{"slug": slug, "session_token": token}, nil); !strings.Contains(got, opsMarker) {
			t.Errorf("get_skill(%s) z kodem sesji nie oddał treści", slug)
		}
		if got := callV2Tool(t, h, "get_skill", map[string]any{"slug": slug}, map[string]string{"Authorization": "Bearer testtoken"}); !strings.Contains(got, opsMarker) {
			t.Errorf("get_skill(%s) z tokenem właściciela nie oddał treści", slug)
		}
		if got := callV2Tool(t, h, "get_skill", map[string]any{"slug": slug}, nil); strings.Contains(got, opsMarker) {
			t.Errorf("get_skill(%s) bez niczego oddał treść", slug)
		}
	}
}

func TestEveryToolHasAnnotation(t *testing.T) {
	h := harkFixture(t)
	tools := toolsListAnnotations(t, h)
	if len(tools) != len(v2.ToolNames()) {
		t.Fatalf("tools/list zwrócił %d narzędzi, ToolNames %d", len(tools), len(v2.ToolNames()))
	}
	for name, a := range tools {
		if a == nil {
			t.Errorf("%s nie ma annotations", name)
		}
	}
	if a := tools["read_content"]; a == nil || a["readOnlyHint"] != true {
		t.Errorf("read_content nie jest read-only: %v", a)
	}
	if a := tools["delete_skill"]; a == nil || a["destructiveHint"] != true || a["readOnlyHint"] == true {
		t.Errorf("delete_skill nie jest oznaczone jako niszczące: %v", a)
	}
	if a := tools["leave_message"]; a == nil || a["destructiveHint"] != false || a["readOnlyHint"] == true {
		t.Errorf("leave_message powinno być zapisem bez niszczenia: %v", a)
	}
}

func toolsListAnnotations(t *testing.T, h http.Handler) map[string]map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
		"params": map[string]any{"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
			"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "hark_test", "version": "1"},
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}},
	})
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "tools/list")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	raw := rec.Body.String()
	for _, p := range []string{"event: message\n", "data: "} {
		raw = strings.Replace(raw, p, "", 1)
	}
	var env struct {
		Result struct {
			Tools []struct {
				Name        string         `json:"name"`
				Annotations map[string]any `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &env); err != nil {
		t.Fatalf("tools/list: %v — %s", err, raw)
	}
	out := map[string]map[string]any{}
	for _, tl := range env.Result.Tools {
		out[tl.Name] = tl.Annotations
	}
	return out
}

func TestVaultGetRejectsNegativeArguments(t *testing.T) {
	h := harkFixture(t)
	owner := map[string]string{"Authorization": "Bearer testtoken"}
	for _, args := range []map[string]any{
		{"doc_slug": "x", "offset": -5},
		{"doc_slug": "x", "max_chars": -1},
	} {
		got := callV2Tool(t, h, "mysloodsiewnia_get", args, owner)
		if !strings.Contains(got, "invalid_args") {
			t.Errorf("mysloodsiewnia_get(%v) = %.200s, chcę invalid_args", args, got)
		}
	}
}

// Jeden kształt odmowy: wynik narzędzia z isError i krótkim kodem, nie
// błąd protokołu dla jednych narzędzi i zwykły tekst dla innych.
func TestRefusalsAreToolErrors(t *testing.T) {
	h := harkFixture(t)
	for _, c := range []struct {
		tool string
		args map[string]any
		code string
	}{
		{"read_content", map[string]any{"slug": "nie-ma-takiego"}, "not_found:"},
		{"read_content", map[string]any{}, "invalid_args:"},
		{"bootstrap_session", map[string]any{"code": "zły kod"}, "Niepoprawne"},
		{"upsert_skill", map[string]any{"slug": "x", "body": "y"}, "Unauthorized"},
		{"mysloodsiewnia_search", map[string]any{"query": "x"}, "Unauthorized"},
	} {
		raw := callV2ToolRaw(t, h, c.tool, c.args)
		if !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, c.code) {
			t.Errorf("%s(%v): chcę isError i %q, jest %.250s", c.tool, c.args, c.code, raw)
		}
	}
}

func callV2ToolRaw(t *testing.T, h http.Handler, tool string, args map[string]any) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args, "_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
			"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "hark_test", "version": "1"},
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}},
	})
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", "2026-07-28")
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", tool)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Body.String()
}
