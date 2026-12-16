package krag

import (
	"encoding/base64"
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
					Slug   string   `json:"doc_slug"`
					Slugs  []string `json:"doc_slugs"`
					Offset int      `json:"offset"`
				}
				_ = json.Unmarshal(op.Args, &a)
				var res []byte
				switch op.Kind {
				case mysloodsiewnia.OpKragList:
					docs := []map[string]any{}
					for _, sl := range a.Slugs {
						d := map[string]any{"slug": sl, "title": "Tytuł " + sl, "doc_type": "note", "found": true}
						if sl == "a" {
							d["file_type"], d["file_bytes"] = "pdf", 1234
						}
						docs = append(docs, d)
					}
					docs = append(docs, map[string]any{"slug": "obcy", "title": "nie z kręgu"})
					res, _ = json.Marshal(map[string]any{"docs": docs})
				case mysloodsiewnia.OpKragFile:
					switch a.Slug {
					case "a":
						res, _ = json.Marshal(map[string]any{"found": true, "file": map[string]any{
							"name": "a.pdf", "mime": "application/pdf", "size": 4,
							"data": base64.StdEncoding.EncodeToString([]byte("%PDF"))}})
					case "b":
						res, _ = json.Marshal(map[string]any{"found": true, "file": nil})
					default:
						res, _ = json.Marshal(map[string]any{"found": true, "too_big": 50 << 20})
					}
				default:
					next := a.Offset + 5
					res, _ = json.Marshal(map[string]any{"found": true, "doc": map[string]any{
						"slug": a.Slug, "title": "Tytuł " + a.Slug, "doc_type": "note",
						"text": "treść dokumentu " + a.Slug, "offset": a.Offset,
						"total_chars": 100, "next_offset": next}})
				}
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
	if b.ExpiresAt.Year() < ForeverYear {
		t.Error("krąg z datą 2099 nie jest bezterminowy")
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
	svc := NewService(cfgWith(fixture(t), []string{"doc:a", "doc:b", "doc:c", "skill:code-review"}, time.Now().Add(time.Hour)), br)
	seen := make(chan *mysloodsiewnia.Op, 20)
	stop := make(chan struct{})
	defer close(stop)
	fakeVault(t, br.q, seen, stop)
	b, _ := svc.Open(phrase, "ip")

	// Spis: tylko metadane, kolejność i zawartość z kręgu, nie ze skarbca.
	docs, stat := svc.Index(b)
	if stat != "" || len(docs) != 3 || docs[0].Title != "Tytuł a" || docs[0].FileType != "pdf" {
		t.Fatalf("spis: %q %+v", stat, docs)
	}
	op := <-seen
	if op.Kind != mysloodsiewnia.OpKragList || op.TokenID != "krag:antek" ||
		strings.Join(op.Scopes, ",") != "doc:a,doc:b,doc:c" {
		t.Fatalf("op spisu: kind=%s token=%s scopes=%v", op.Kind, op.TokenID, op.Scopes)
	}

	// Plik: oryginał, brak pliku, za duży.
	if f := svc.File(b, "a"); f.Status != "" || string(f.Data) != "%PDF" || f.MIME != "application/pdf" {
		t.Fatalf("plik a: %+v", f)
	}
	if f := svc.File(b, "b"); f.Status != "no_file" {
		t.Fatalf("plik b: %+v", f)
	}
	if f := svc.File(b, "c"); f.Status != "too_big" {
		t.Fatalf("plik c: %+v", f)
	}
	if p := svc.Doc(b, "a", 0); p.Status != "" || !strings.Contains(p.Text, "treść dokumentu a") {
		t.Fatalf("tekst a: %+v", p)
	}

	// Slug spoza kręgu nie trafia nawet do kolejki.
	for len(seen) > 0 {
		<-seen
	}
	if f := svc.File(b, "cudzy"); f.Status != "not_found" {
		t.Fatalf("plik spoza kręgu: %+v", f)
	}
	if p := svc.Doc(b, "cudzy", 0); p.Status != "not_found" {
		t.Fatalf("dokument spoza kręgu: %+v", p)
	}
	select {
	case op := <-seen:
		t.Fatalf("slug spoza kręgu poszedł do skarbca: %s", op.Args)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestIndexOfflineDoesNotWait(t *testing.T) {
	br := fakeBridge{l: mysloodsiewnia.New(), q: mysloodsiewnia.NewQueue()}
	svc := NewService(cfgWith(fixture(t), []string{"doc:a"}, time.Now().Add(time.Hour)), br)
	b, _ := svc.Open(phrase, "ip")
	start := time.Now()
	docs, stat := svc.Index(b)
	if stat != "offline" || len(docs) != 1 || docs[0].Slug != "a" || time.Since(start) > time.Second {
		t.Fatalf("offline: %q %+v po %v", stat, docs, time.Since(start))
	}
	if f := svc.File(b, "a"); f.Status != "offline" {
		t.Fatalf("plik offline: %+v", f)
	}
}
