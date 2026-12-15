package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kapoost/humanmcp-go/internal/auth"
	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/content"
)

// new.html once referenced .Piece.HumanUse, a field Piece never had. With a
// piece in the data the template aborted mid-form, the edit page lost its
// submit buttons, and the server still answered 200. Render both the empty
// form and the edit form and require the whole page.
func TestNewAndEditFormsRenderCompletely(t *testing.T) {
	dir := t.TempDir()
	store := content.NewStore(dir)
	h := NewHandler(&config.Config{ContentDir: dir}, store, auth.New(""))
	if err := store.Save(&content.Piece{Slug: "p", Title: "t", Body: "b", Lang: "pl", License: "cc-by"}); err != nil {
		t.Fatal(err)
	}

	for name, call := range map[string]func() string{
		"new": func() string {
			w := httptest.NewRecorder()
			h.handleNew(w, httptest.NewRequest("GET", "/new", nil))
			return w.Body.String()
		},
		"edit": func() string {
			w := httptest.NewRecorder()
			h.handleEdit(w, httptest.NewRequest("GET", "/edit/p", nil))
			return w.Body.String()
		},
	} {
		body := call()
		if strings.Contains(body, "template error") {
			i := strings.Index(body, "template error")
			t.Errorf("%s: %s", name, body[i:min(len(body), i+200)])
		}
		if !strings.Contains(body, `id="btn-sign"`) {
			t.Errorf("%s: form was cut short — submit button missing", name)
		}
		// handleNew/handleEdit never read these, so offering them only
		// pretends to save what is silently dropped.
		for _, dead := range []string{`name="price"`, `name="lang"`, `name="human_use"`, `name="agent_use"`} {
			if strings.Contains(body, dead) {
				t.Errorf("%s: form offers %s, which the handler never saves", name, dead)
			}
		}
	}
}
