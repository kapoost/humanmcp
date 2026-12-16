package v2_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kapoost/humanmcp-go/internal/auth"
	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/content"
	"github.com/kapoost/humanmcp-go/internal/mcp"
	v2 "github.com/kapoost/humanmcp-go/internal/mcp/v2"
	"github.com/kapoost/humanmcp-go/internal/mysloodsiewnia"
	"github.com/kapoost/humanmcp-go/internal/rituals"
)

// TestVaultExposureIsLimitedToConfiguredTypes pins the rule that humanMCP
// exposes only cfg.VaultTypes of the vault, to every caller, and that a
// caller left with no type is refused rather than sent unscoped.
func TestVaultExposureIsLimitedToConfiguredTypes(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"personas", "skills", "blobs", "collections", "provenance", "messages", "questions", "memory", "journals", "rituals", "stats"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0755); err != nil {
			t.Fatal(err)
		}
	}
	future := time.Now().Add(time.Hour)
	cfg := &config.Config{
		AuthorName:    "test",
		Domain:        "test.example",
		ContentDir:    dir,
		EditToken:     "testtoken",
		SessionSecret: "test-session-secret",
		VaultTypes:    []string{"literatura", "textbook"},
		FriendTokens: map[string]*config.FriendTokenSpec{
			// Only /krag scopes — the shape that used to see the whole vault.
			"krag-only": {Token: "friend-krag", Scopes: []string{"persona:hodor", "skill:x"}, ExpiresAt: future},
			"lit":       {Token: "friend-lit", Scopes: []string{"literatura", "pdf"}, ExpiresAt: future},
			"star":      {Token: "friend-star", Scopes: []string{"*"}, ExpiresAt: future},
		},
	}
	backend := mcp.NewBackend(cfg, content.NewStore(dir), auth.New("testtoken"), rituals.New(cfg))
	live := mysloodsiewnia.New()
	live.Update("sha", time.Now(), time.Now(), true)
	queue := mysloodsiewnia.NewQueue()
	backend.SetBridge(live, queue)
	h := v2.New(cfg, backend)

	// Fake vault: complete every op and record what it was sent.
	type seen struct {
		TokenID string
		Scopes  []string
	}
	var mu sync.Mutex
	var ops []seen
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, op := range queue.Pending(10) {
				mu.Lock()
				ops = append(ops, seen{op.TokenID, op.Scopes})
				mu.Unlock()
				_ = queue.Complete(op.ID, mysloodsiewnia.OpApplied, json.RawMessage(`[]`), "")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(ops)
	}
	lastOp := func() seen {
		mu.Lock()
		defer mu.Unlock()
		if len(ops) == 0 {
			return seen{}
		}
		return ops[len(ops)-1]
	}
	bearer := func(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

	t.Run("anonymous is refused", func(t *testing.T) {
		got := callV2Tool(t, h, "mysloodsiewnia_list", map[string]any{}, nil)
		if !strings.HasPrefix(got, "Unauthorized") {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("friend with only krag scopes is refused, not sent unscoped", func(t *testing.T) {
		n := count()
		got := callV2Tool(t, h, "mysloodsiewnia_search", map[string]any{"query": "x"}, bearer("friend-krag"))
		if !strings.HasPrefix(got, "Unauthorized") {
			t.Fatalf("got %q", got)
		}
		if count() != n {
			t.Fatal("an op reached the vault")
		}
	})

	t.Run("owner reads are scoped to the exposed types", func(t *testing.T) {
		got := callV2Tool(t, h, "mysloodsiewnia_list", map[string]any{}, bearer("testtoken"))
		if !strings.Contains(got, `"status": "online"`) {
			t.Fatalf("got %q", got)
		}
		op := lastOp()
		if op.TokenID != "owner" || strings.Join(op.Scopes, ",") != "literatura,textbook" {
			t.Fatalf("vault got %+v", op)
		}
		got = callV2Tool(t, h, "mysloodsiewnia_list", map[string]any{"doc_type": "contact"}, bearer("testtoken"))
		if !strings.Contains(got, "out_of_scope") {
			t.Fatalf("owner reached an unexposed type: %q", got)
		}
	})

	t.Run("session token as argument reads the exposed types", func(t *testing.T) {
		tok := mcp.GenerateSessionToken(cfg.SessionSecret)
		got := callV2Tool(t, h, "mysloodsiewnia_search", map[string]any{"query": "wiersz", "session_token": tok}, nil)
		if !strings.Contains(got, `"status": "online"`) {
			t.Fatalf("got %q", got)
		}
		if op := lastOp(); op.TokenID != "~session" || strings.Join(op.Scopes, ",") != "literatura,textbook" {
			t.Fatalf("vault got %+v", op)
		}
	})

	t.Run("friend scopes are narrowed to the exposed types", func(t *testing.T) {
		callV2Tool(t, h, "mysloodsiewnia_list", map[string]any{}, bearer("friend-lit"))
		if op := lastOp(); strings.Join(op.Scopes, ",") != "literatura" {
			t.Fatalf("vault got %+v", op)
		}
		callV2Tool(t, h, "mysloodsiewnia_list", map[string]any{}, bearer("friend-star"))
		if op := lastOp(); strings.Join(op.Scopes, ",") != "literatura,textbook" {
			t.Fatalf("wildcard friend got %+v", op)
		}
	})

	t.Run("session token cannot write", func(t *testing.T) {
		tok := mcp.GenerateSessionToken(cfg.SessionSecret)
		got := callV2Tool(t, h, "mysloodsiewnia_write", map[string]any{"doc_type": "note", "title": "t", "body": "b"}, bearer(tok))
		if !strings.HasPrefix(got, "Unauthorized") {
			t.Fatalf("got %q", got)
		}
	})
}

func TestVaultNothingExposedByDefault(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{AuthorName: "t", ContentDir: dir, EditToken: "testtoken"}
	backend := mcp.NewBackend(cfg, content.NewStore(dir), auth.New("testtoken"), rituals.New(cfg))
	h := v2.New(cfg, backend)
	got := callV2Tool(t, h, "mysloodsiewnia_list", map[string]any{}, map[string]string{"Authorization": "Bearer testtoken"})
	if !strings.Contains(got, "not_shared") {
		t.Fatalf("got %q", got)
	}
}

func TestParseVaultTypes(t *testing.T) {
	got := config.ParseVaultTypes(" literatura, *, persona:x ,textbook,literatura,")
	if strings.Join(got, ",") != "literatura,textbook" {
		t.Fatalf("got %v", got)
	}
}

// TestSessionSecretIsNotACredential pins the 2026-12-16 cleanup: the key
// that signs session tokens is neither an owner token nor a session code.
func TestSessionSecretIsNotACredential(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{AuthorName: "t", ContentDir: dir, EditToken: "testtoken",
		SessionSecret: "signing-only-secret", VaultTypes: []string{"literatura"}}
	backend := mcp.NewBackend(cfg, content.NewStore(dir), auth.New("testtoken"), rituals.New(cfg))
	h := v2.New(cfg, backend)
	got := callV2Tool(t, h, "mysloodsiewnia_list", map[string]any{}, map[string]string{"Authorization": "Bearer signing-only-secret"})
	if !strings.HasPrefix(got, "Unauthorized") {
		t.Fatalf("session secret accepted as owner token: %q", got)
	}
	if backend.ValidateSessionCode("signing-only-secret") {
		t.Fatal("session secret accepted as a session code")
	}
	if !backend.IsOwnerRequestByHeaders(map[string][]string{"Authorization": {"Bearer testtoken"}}) {
		t.Fatal("edit token no longer accepted")
	}
}
