package krag

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kapoost/humanmcp-go/internal/mysloodsiewnia"
)

type fakeBridge struct {
	l *mysloodsiewnia.Liveness
	q *mysloodsiewnia.Queue
}

func (f fakeBridge) Liveness() *mysloodsiewnia.Liveness { return f.l }
func (f fakeBridge) BridgeQueue() *mysloodsiewnia.Queue { return f.q }

func onlineBridge() fakeBridge {
	l := mysloodsiewnia.New()
	l.Update("test", time.Now(), time.Now(), true)
	return fakeBridge{l: l, q: mysloodsiewnia.NewQueue()}
}

// fakeVault answers every krag_get the way the vault worker would and
// records what it was asked.
func fakeVault(t *testing.T, q *mysloodsiewnia.Queue, seen chan<- *mysloodsiewnia.Op, stop <-chan struct{}) {
	t.Helper()
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, op := range q.Pending(10) {
				seen <- op
				var a struct {
					Slug   string `json:"doc_slug"`
					Offset int    `json:"offset"`
				}
				_ = json.Unmarshal(op.Args, &a)
				next := a.Offset + 5
				res, _ := json.Marshal(map[string]any{"found": true, "doc": map[string]any{
					"slug": a.Slug, "title": "Tytuł " + a.Slug, "doc_type": "note",
					"text": "treść dokumentu " + a.Slug, "offset": a.Offset,
					"total_chars": 100, "next_offset": next}})
				_ = q.Complete(op.ID, mysloodsiewnia.OpApplied, res, "")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

func TestDocOnlyKragResolvesAndIsForever(t *testing.T) {
	cfg := cfgWith(fixture(t), []string{"doc:notatka-a"}, time.Date(2099, 12, 31, 0, 0, 0, 0, time.UTC))
	b, ok := Resolve(cfg, phrase)
	if !ok || len(b.Docs) != 1 || b.Docs[0] != "notatka-a" {
		t.Fatalf("krąg z samym dokumentem: ok=%v docs=%v", ok, b)
	}
	if out := Render(b, "kapoost", "x"); !strings.Contains(out, "bezterminowa") {
		t.Error("krąg z datą 2099 nie jest opisany jako bezterminowy")
	}
}

// Poprawne hasło używane często (stronicowanie) nie blokuje; pięć złych tak.
func TestOnlyMissesLockTheClient(t *testing.T) {
	svc := NewService(cfgWith(fixture(t), fullScopes(), time.Now().Add(time.Hour)), nil)
	for i := 0; i < 20; i++ {
		if _, ok := svc.Open(phrase, "ip-a"); !ok {
			t.Fatalf("poprawne hasło odrzucone przy wywołaniu %d", i+1)
		}
	}
	for i := 0; i < MissesPerHour; i++ {
		svc.Open("zła fraza", "ip-b")
	}
	if _, ok := svc.Open(phrase, "ip-b"); ok {
		t.Fatal("po wyczerpaniu limitu złych prób poprawne hasło przeszło")
	}
	if _, ok := svc.Open(phrase, "ip-a"); !ok {
		t.Fatal("blokada jednego klienta objęła innego")
	}
}

func TestDocsGoThroughBridgeScopedToTheKrag(t *testing.T) {
	br := onlineBridge()
	svc := NewService(cfgWith(fixture(t), []string{"doc:a", "doc:b", "skill:code-review"}, time.Now().Add(time.Hour)), br)
	seen := make(chan *mysloodsiewnia.Op, 10)
	stop := make(chan struct{})
	defer close(stop)
	fakeVault(t, br.q, seen, stop)

	b, _ := svc.Open(phrase, "ip")
	pages := svc.Docs(b)
	if len(pages) != 2 || pages[0].Status != "" || pages[0].Title != "Tytuł a" {
		t.Fatalf("strony dokumentów: %+v", pages)
	}
	op := <-seen
	if op.Kind != mysloodsiewnia.OpKragGet || op.TokenID != "krag:antek" ||
		strings.Join(op.Scopes, ",") != "doc:a,doc:b" {
		t.Fatalf("op do skarbca: kind=%s token=%s scopes=%v", op.Kind, op.TokenID, op.Scopes)
	}
	out := RenderWith(b, "kapoost", "x", pages, func(s string, n int) string { return "DALEJ:" + s })
	for _, want := range []string{"## Dokumenty", "treść dokumentu a", "DALEJ:b", "Code review"} {
		if !strings.Contains(out, want) {
			t.Errorf("paczka nie zawiera %q", want)
		}
	}

	// Slug spoza kręgu nie trafia nawet do kolejki.
	if p := svc.Doc(b, "cudzy", 0); p.Status != "not_found" {
		t.Fatalf("dokument spoza kręgu: %+v", p)
	}
	select {
	case op := <-seen:
		if strings.Contains(string(op.Args), "cudzy") {
			t.Fatal("slug spoza kręgu poszedł do skarbca")
		}
	case <-time.After(50 * time.Millisecond):
	}
}

func TestDocsOfflineDoNotWait(t *testing.T) {
	br := fakeBridge{l: mysloodsiewnia.New(), q: mysloodsiewnia.NewQueue()}
	svc := NewService(cfgWith(fixture(t), []string{"doc:a"}, time.Now().Add(time.Hour)), br)
	b, _ := svc.Open(phrase, "ip")
	start := time.Now()
	p := svc.Docs(b)
	if p[0].Status != "offline" || time.Since(start) > time.Second {
		t.Fatalf("offline: %+v po %v", p, time.Since(start))
	}
	if !strings.Contains(RenderWith(b, "k", "x", p, nil), "wyłączony") {
		t.Error("paczka nie mówi, że skarbiec jest wyłączony")
	}
}
