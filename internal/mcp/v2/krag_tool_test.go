package v2_test

import (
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

// open_krag needs nothing but the password: no session, no header.
func TestOpenKragWithPasswordOnly(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	skill := `{"slug":"ster","category":"zeglarstwo","title":"Ster","body":"Trzymaj kurs na latarnię."}`
	if err := os.WriteFile(filepath.Join(dir, "skills", "ster.json"), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{AuthorName: "kapoost", ContentDir: dir, EditToken: "testtoken",
		FriendTokens: map[string]*config.FriendTokenSpec{
			"zaloga": {Token: "Wiatr od lądu", Scopes: []string{"skill:ster", "doc:log"},
				ExpiresAt: time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC)},
		}}
	h := v2.New(cfg, mcp.NewBackend(cfg, content.NewStore(dir), auth.New("testtoken"), rituals.New(cfg)))

	got := callV2Tool(t, h, "open_krag", map[string]any{"phrase": "wiatr-od-ladu"}, map[string]string{"Fly-Client-IP": "192.0.2.1"})
	for _, want := range []string{"Trzymaj kurs na latarnię.", "bezterminowa", "wyłączony"} {
		if !strings.Contains(got, want) {
			t.Errorf("open_krag nie zawiera %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "zaloga") {
		t.Error("open_krag ujawnia slug kręgu")
	}
	if miss := callV2Tool(t, h, "open_krag", map[string]any{"phrase": "zła fraza"}, map[string]string{"Fly-Client-IP": "192.0.2.2"}); miss != "Nie ma takiego kręgu." {
		t.Errorf("złe hasło: %q", miss)
	}
	if other := callV2Tool(t, h, "open_krag", map[string]any{"phrase": "wiatr od lądu", "doc_slug": "cudzy"}, map[string]string{"Fly-Client-IP": "192.0.2.1"}); other != "Nie ma takiego kręgu." {
		t.Errorf("dokument spoza kręgu: %q", other)
	}
}
