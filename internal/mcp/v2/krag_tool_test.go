package v2_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kapoost/humanmcp-go/internal/auth"
	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/content"
	"github.com/kapoost/humanmcp-go/internal/mcp"
	v2 "github.com/kapoost/humanmcp-go/internal/mcp/v2"
	"github.com/kapoost/humanmcp-go/internal/rituals"
)

const (
	kragSkillBody = "Trzymaj kurs na latarnię."
	kragMiraBody  = "Jestem Mira. Pytam o założenia zanim o rozwiązania. OSTATNIE ZDANIE MIRY."
	kragHermes    = "Jestem Hermes. ZDANIE KTORE NIE MOZE WYCIEC."
)

func kragToolFixture(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"skills", "personas"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	skill := `{"slug":"ster","category":"zeglarstwo","title":"Ster","body":"` + kragSkillBody + `"}`
	files := map[string]string{
		"skills/ster.json":   skill,
		"personas/mira.md":   "---\nslug: mira\ntitle: Mira\nrole: architektura\n---\n" + kragMiraBody + "\n",
		"personas/hermes.md": "---\nslug: hermes\ntitle: Hermes\nrole: proces\n---\n" + kragHermes + "\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{AuthorName: "kapoost", ContentDir: dir, EditToken: "testtoken",
		FriendTokens: map[string]*config.FriendTokenSpec{
			"zaloga": {Token: "Wiatr od lądu", Scopes: []string{"skill:ster", "persona:mira", "doc:log"},
				ExpiresAt: time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)},
		}}
	return v2.New(cfg, mcp.NewBackend(cfg, content.NewStore(dir), auth.New("testtoken"), rituals.New(cfg)))
}

// Spis bez treści; każdy zasób osobno; samo hasło, bez sesji i nagłówków.
func TestOpenKragIndexThenOneItem(t *testing.T) {
	h := kragToolFixture(t)
	ip := map[string]string{"Fly-Client-IP": "192.0.2.1"}
	call := func(args map[string]any) string { return callV2Tool(t, h, "open_krag", args, ip) }

	index := call(map[string]any{"phrase": "wiatr-od-ladu"})
	for _, want := range []string{"skill:ster", "persona:mira", "doc:log", "bezterminowy", "Dostępność:", "nie jest podłączony"} {
		if !strings.Contains(index, want) {
			t.Errorf("spis nie zawiera %q:\n%s", want, index)
		}
	}
	for _, leak := range []string{kragSkillBody, kragMiraBody, "zaloga", "hermes"} {
		if strings.Contains(index, leak) {
			t.Errorf("spis zawiera %q — miał być bez treści", leak)
		}
	}

	if got := call(map[string]any{"phrase": "wiatr od lądu", "item": "skill:ster"}); !strings.Contains(got, kragSkillBody) {
		t.Errorf("skill: %q", got)
	}
	// Narada u przyjaciela potrzebuje pełnego promptu, do ostatniego zdania.
	if got := call(map[string]any{"phrase": "wiatr od lądu", "item": "persona:mira"}); !strings.Contains(got, kragMiraBody) {
		t.Errorf("persona: %q", got)
	}
	if got := call(map[string]any{"phrase": "wiatr od lądu", "item": "doc:log"}); !strings.Contains(got, "nie jest podłączony") || !strings.Contains(got, "Skille i persony") {
		t.Errorf("dokument przy wyłączonym skarbcu: %q", got)
	}
	for _, item := range []string{"persona:hermes", "doc:cudzy", "skill:nie-ma", "cokolwiek"} {
		if got := call(map[string]any{"phrase": "wiatr od lądu", "item": item}); got != "Nie ma takiego kręgu." || strings.Contains(got, kragHermes) {
			t.Errorf("%s spoza kręgu: %q", item, got)
		}
	}
	if miss := callV2Tool(t, h, "open_krag", map[string]any{"phrase": "zła fraza"}, map[string]string{"Fly-Client-IP": "192.0.2.2"}); miss != "Nie ma takiego kręgu." {
		t.Errorf("złe hasło: %q", miss)
	}
}
