package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kapoost/humanmcp-go/internal/auth"
	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/content"
)

const kragPhrase = "a w sercu wciąż ta sama cisza"

func kragFixture(t *testing.T) *http.ServeMux {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"personas", "skills"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	persona := "---\nslug: mira\ntitle: Mira\nrole: architektura\n---\nJestem Mira. Pytam o założenia.\n"
	if err := os.WriteFile(filepath.Join(dir, "personas", "mira.md"), []byte(persona), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		ContentDir: dir,
		AuthorName: "kapoost",
		Domain:     "kapoost.humanmcp.net",
		FriendTokens: map[string]*config.FriendTokenSpec{
			"antek": {
				Token:     kragPhrase,
				Scopes:    []string{"persona:mira"},
				ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
			},
		},
	}
	store := content.NewStore(dir)
	_ = store.Load()
	h := NewHandler(cfg, store, auth.New(""))
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	return mux
}

func get(t *testing.T, mux *http.ServeMux, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	// Distinct IP per call site unless the test overrides it — the bucket is
	// per-IP and would otherwise leak between subtests.
	req.Header.Set("Fly-Client-IP", "198.51.100."+path[len(path)-1:])
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// /krag/ nie oddaje treści i niczego nie sprawdza: ta sama odpowiedź dla
// dobrego hasła, złego i śmieci, bez promptów — kręgi otwiera się przez MCP.
func TestKragPageIsStaticInstructions(t *testing.T) {
	mux := kragFixture(t)
	good := get(t, mux, "/krag/"+strings.ReplaceAll(kragPhrase, " ", "%20"))
	if good.Code != http.StatusOK || !strings.Contains(good.Body.String(), "open_krag") ||
		!strings.Contains(good.Body.String(), "https://kapoost.humanmcp.net/mcp") {
		t.Fatalf("strona kręgu: %d %q", good.Code, good.Body.String())
	}
	if strings.Contains(good.Body.String(), "Jestem Mira") {
		t.Fatal("strona kręgu oddaje treść persony")
	}
	for _, path := range []string{"/krag/zla-fraza", "/krag/", "/krag/a/b"} {
		if rec := get(t, mux, path); rec.Code != good.Code || rec.Body.String() != good.Body.String() {
			t.Errorf("%s różni się od strony dla dobrego hasła", path)
		}
	}
}

func TestRobotsDisallowsKrag(t *testing.T) {
	mux := kragFixture(t)
	rec := get(t, mux, "/robots.txt")
	if !strings.Contains(rec.Body.String(), "Disallow: /krag/") {
		t.Errorf("robots.txt nie wyklucza /krag/: %q", rec.Body.String())
	}
}
