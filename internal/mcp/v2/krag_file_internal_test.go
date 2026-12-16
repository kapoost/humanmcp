package v2

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/krag"
	"github.com/kapoost/humanmcp-go/internal/mysloodsiewnia"
)

type onlineVault struct {
	l *mysloodsiewnia.Liveness
	q *mysloodsiewnia.Queue
}

func (v onlineVault) Liveness() *mysloodsiewnia.Liveness { return v.l }
func (v onlineVault) BridgeQueue() *mysloodsiewnia.Queue { return v.q }

// Dokument z kręgu przychodzi jako oryginalny plik — zasób MCP z danymi
// binarnymi dla PDF, z tekstem dla .md — a bez pliku jako tekst z indeksu.
func TestKragDocComesAsOriginalFile(t *testing.T) {
	v := onlineVault{l: mysloodsiewnia.New(), q: mysloodsiewnia.NewQueue()}
	v.l.Update("test", time.Now(), time.Now(), true)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, op := range v.q.Pending(10) {
				var a struct {
					Slug string `json:"doc_slug"`
				}
				_ = json.Unmarshal(op.Args, &a)
				var res []byte
				switch {
				case op.Kind == mysloodsiewnia.OpKragFile && a.Slug == "ksiazka":
					res, _ = json.Marshal(map[string]any{"found": true, "file": map[string]any{
						"name": "ksiazka.pdf", "mime": "application/pdf", "size": 8,
						"data": base64.StdEncoding.EncodeToString([]byte("%PDF-1.4"))}})
				case op.Kind == mysloodsiewnia.OpKragFile && a.Slug == "notatka":
					res, _ = json.Marshal(map[string]any{"found": true, "file": map[string]any{
						"name": "notatka.md", "mime": "text/markdown; charset=utf-8", "size": 6,
						"data": base64.StdEncoding.EncodeToString([]byte("# Rejs"))}})
				case op.Kind == mysloodsiewnia.OpKragFile:
					res, _ = json.Marshal(map[string]any{"found": true, "file": nil, "file_state": "detached", "volume": "myslo"})
				default:
					res, _ = json.Marshal(map[string]any{"found": true, "doc": map[string]any{
						"slug": a.Slug, "title": "Skan", "text": "TEKST Z INDEKSU", "total_chars": 15}})
				}
				_ = v.q.Complete(op.ID, mysloodsiewnia.OpApplied, res, "")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	cfg := &config.Config{FriendTokens: map[string]*config.FriendTokenSpec{
		"z": {Token: "haslo do kregu", Scopes: []string{"doc:ksiazka", "doc:notatka", "doc:skan"},
			ExpiresAt: time.Now().Add(time.Hour)},
	}}
	svc := krag.NewService(cfg, v)
	b, ok := svc.Open("haslo do kregu", "ip")
	if !ok {
		t.Fatal("krąg się nie otworzył")
	}

	res := kragDoc(svc, b, "ksiazka", "", 0)
	if len(res.Content) != 2 {
		t.Fatalf("pdf: %d części", len(res.Content))
	}
	er, ok := res.Content[1].(*sdk.EmbeddedResource)
	if !ok || er.Resource.MIMEType != "application/pdf" || string(er.Resource.Blob) != "%PDF-1.4" {
		t.Fatalf("pdf nie przyszedł jako plik: %#v", res.Content[1])
	}

	er, ok = kragDoc(svc, b, "notatka", "", 0).Content[1].(*sdk.EmbeddedResource)
	if !ok || er.Resource.Text != "# Rejs" || len(er.Resource.Blob) != 0 {
		t.Fatalf("markdown nie przyszedł jako tekstowy plik: %#v", er)
	}

	txt := kragDoc(svc, b, "skan", "", 0).Content[0].(*sdk.TextContent).Text
	if !strings.Contains(txt, "TEKST Z INDEKSU") || !strings.Contains(txt, "dysku zewnętrznym „myslo”, który jest teraz odłączony") {
		t.Fatalf("bez pliku: %q", txt)
	}
	txt = kragDoc(svc, b, "ksiazka", "text", 0).Content[0].(*sdk.TextContent).Text
	if !strings.Contains(txt, "TEKST Z INDEKSU") {
		t.Fatalf("as=text: %q", txt)
	}
}
