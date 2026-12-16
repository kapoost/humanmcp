package krag

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/mysloodsiewnia"
	"github.com/kapoost/humanmcp-go/internal/ratelimit"
)

// A krąg is meant to be used for good — pasted into a friend's assistant,
// paged through by their agent — so the guard counts only wrong phrases:
// MissesPerHour misses from one client and even the right phrase stops
// working for the rest of the hour. CallsPerHour caps everything else.
const (
	MissesPerHour = 5
	CallsPerHour  = 300
	DocPageChars  = 20000
	docWait       = 20 * time.Second
)

// Bridge is the slice of the MCP backend the krąg needs to reach the vault.
type Bridge interface {
	Liveness() *mysloodsiewnia.Liveness
	BridgeQueue() *mysloodsiewnia.Queue
}

// Service opens kręgi for both doors — /krag/<fraza> and the open_krag tool.
type Service struct {
	cfg    *config.Config
	bridge Bridge
	misses *ratelimit.Bucket
	calls  *ratelimit.Bucket
	wait   time.Duration
}

func NewService(cfg *config.Config, bridge Bridge) *Service {
	return &Service{
		cfg:    cfg,
		bridge: bridge,
		misses: ratelimit.New(time.Hour, MissesPerHour, nil),
		calls:  ratelimit.New(time.Hour, CallsPerHour, nil),
		wait:   docWait,
	}
}

// Open resolves a phrase for one client (an IP). Every failure — wrong
// phrase, spent budget — is the same (nil, false).
func (s *Service) Open(phrase, client string) (*Bundle, bool) {
	if s.misses.Full(client) {
		return nil, false
	}
	if ok, _ := s.calls.Allow(client); !ok {
		return nil, false
	}
	b, ok := Resolve(s.cfg, phrase)
	if !ok {
		s.misses.Allow(client)
		return nil, false
	}
	return b, true
}

// DocPage is one page of one krąg document. Status is "" when Text is real;
// otherwise offline, not_found, timeout or error.
type DocPage struct {
	Slug       string `json:"slug"`
	Title      string `json:"title"`
	DocType    string `json:"doc_type"`
	Text       string `json:"text"`
	Offset     int    `json:"offset"`
	TotalChars int    `json:"total_chars"`
	NextOffset *int   `json:"next_offset"`
	Status     string `json:"-"`
}

// Has reports whether slug is one of the bundle's documents.
func (b *Bundle) Has(slug string) bool {
	for _, d := range b.Docs {
		if d == slug {
			return true
		}
	}
	return false
}

// Doc reads one page of a bundle document; slug must belong to the bundle.
func (s *Service) Doc(b *Bundle, slug string, offset int) DocPage {
	return s.collect(s.enqueue(b, slug, offset))
}

// Docs reads the first page of every bundle document, all at once.
func (s *Service) Docs(b *Bundle) []DocPage {
	pending := make([]pendingDoc, 0, len(b.Docs))
	for _, slug := range b.Docs {
		pending = append(pending, s.enqueue(b, slug, 0))
	}
	out := make([]DocPage, 0, len(pending))
	for _, p := range pending {
		out = append(out, s.collect(p))
	}
	return out
}

type pendingDoc struct {
	slug string
	op   *mysloodsiewnia.Op
	q    *mysloodsiewnia.Queue
	stat string
}

func (s *Service) enqueue(b *Bundle, slug string, offset int) pendingDoc {
	p := pendingDoc{slug: slug}
	if !b.Has(slug) {
		p.stat = "not_found"
		return p
	}
	if s.bridge == nil || s.bridge.Liveness() == nil || !s.bridge.Liveness().IsOnline() || s.bridge.BridgeQueue() == nil {
		p.stat = "offline"
		return p
	}
	if offset < 0 {
		offset = 0
	}
	args, _ := json.Marshal(map[string]any{"doc_slug": slug, "offset": offset, "max_chars": DocPageChars})
	scopes := make([]string, 0, len(b.Docs))
	for _, d := range b.Docs {
		scopes = append(scopes, config.ScopePrefixDoc+d)
	}
	p.q = s.bridge.BridgeQueue()
	p.op = p.q.EnqueueScoped(mysloodsiewnia.OpKragGet, args, "krag:"+b.TokenID, scopes)
	return p
}

func (s *Service) collect(p pendingDoc) DocPage {
	page := DocPage{Slug: p.slug, Status: p.stat}
	if p.op == nil {
		return page
	}
	done, ok := p.q.WaitFor(p.op.ID, s.wait)
	switch {
	case !ok:
		page.Status = "timeout"
	case done.State == mysloodsiewnia.OpFailed:
		page.Status = "error"
	default:
		var res struct {
			Found bool    `json:"found"`
			Doc   DocPage `json:"doc"`
		}
		if json.Unmarshal(done.Result, &res) != nil || !res.Found {
			page.Status = "not_found"
			return page
		}
		page = res.Doc
		page.Slug = p.slug
	}
	return page
}

func writeDoc(sb *strings.Builder, d DocPage, more func(string, int) string) {
	title := d.Title
	if title == "" {
		title = d.Slug
	}
	sb.WriteString("### " + title)
	if d.DocType != "" {
		sb.WriteString(fmt.Sprintf(" (%s)", d.DocType))
	}
	sb.WriteString("\n\n")
	switch d.Status {
	case "":
	case "offline":
		sb.WriteString("_Skarbiec, w którym leży ten dokument, jest teraz wyłączony. Spróbuj później._\n\n")
		return
	case "timeout":
		sb.WriteString("_Skarbiec nie odpowiedział na czas. Spróbuj ponownie._\n\n")
		return
	default:
		sb.WriteString("_Tego dokumentu nie udało się wczytać._\n\n")
		return
	}
	if d.Offset > 0 {
		sb.WriteString(fmt.Sprintf("_(od znaku %d z %d)_\n\n", d.Offset, d.TotalChars))
	}
	sb.WriteString(strings.TrimSpace(d.Text))
	sb.WriteString("\n\n")
	if d.NextOffset != nil && more != nil {
		sb.WriteString(fmt.Sprintf("_Dokument ma %d znaków; ciąg dalszy: %s_\n\n", d.TotalChars, more(d.Slug, *d.NextOffset)))
	}
}

// RenderDoc renders a single page, for "read on" requests.
func RenderDoc(d DocPage, more func(string, int) string) string {
	var sb strings.Builder
	writeDoc(&sb, d, more)
	return sb.String()
}
