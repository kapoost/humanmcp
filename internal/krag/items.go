package krag

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/mysloodsiewnia"
)

// FileCap is the largest original a krąg hands over whole. The file crosses
// the bridge as base64 JSON and sits in this 256 MB VM a few times over, so
// one at a time and not much bigger than a long book.
const (
	FileCap  = 10 << 20
	fileWait = 60 * time.Second
)

// DocInfo is one krąg document as the index shows it: no content.
type DocInfo struct {
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	DocType   string `json:"doc_type"`
	FileType  string `json:"file_type"`  // "pdf", "txt", … ; "" when no original is on disk
	FileBytes int64  `json:"file_bytes"` // size of that original
	FileState string `json:"file_state"` // file, detached, missing, none
	Volume    string `json:"volume"`     // the detached disk, for detached
	Found     bool   `json:"found"`
}

// Availability is the vault's plain-language state for the reader: Mac
// offline since when, index rebuilding, external disk detached.
func (s *Service) Availability() string {
	if s.bridge == nil || s.bridge.Liveness() == nil {
		return "Skarbiec nie jest podłączony do tego serwera."
	}
	return s.bridge.Liveness().Get().Availability(time.Now())
}

// WhyNoFile turns the vault's file_state into a sentence for the reader.
func WhyNoFile(state, volume string) string {
	switch state {
	case "detached":
		return "Oryginał leży na dysku zewnętrznym „" + volume + "”, który jest teraz odłączony."
	case "missing":
		return "Oryginału nie ma tam, gdzie skarbiec go zapisał (plik usunięty albo przeniesiony)."
	case "none":
		return "Ten dokument nie ma pliku oryginału, jest tylko tekst."
	}
	return "Oryginał jest teraz niedostępny."
}

// Index asks the vault what the krąg's documents are. status is "" when the
// vault answered, else offline / timeout / error — the slugs are still
// listed so the agent knows what it may ask for later.
func (s *Service) Index(b *Bundle) ([]DocInfo, string) {
	if len(b.Docs) == 0 {
		return nil, ""
	}
	fallback := make([]DocInfo, 0, len(b.Docs))
	for _, d := range b.Docs {
		fallback = append(fallback, DocInfo{Slug: d})
	}
	op, q, stat := s.send(b, mysloodsiewnia.OpKragList, map[string]any{"doc_slugs": b.Docs})
	if stat != "" {
		return fallback, stat
	}
	done, ok := q.WaitFor(op.ID, s.wait)
	if !ok {
		return fallback, "timeout"
	}
	if done.State == mysloodsiewnia.OpFailed {
		return fallback, "error"
	}
	var res struct {
		Docs []DocInfo `json:"docs"`
	}
	if json.Unmarshal(done.Result, &res) != nil {
		return fallback, "error"
	}
	got := map[string]DocInfo{}
	for _, d := range res.Docs {
		got[d.Slug] = d
	}
	out := make([]DocInfo, 0, len(b.Docs))
	for _, slug := range b.Docs { // krąg order, and nothing the krąg doesn't name
		if d, ok := got[slug]; ok {
			out = append(out, d)
		} else {
			out = append(out, DocInfo{Slug: slug})
		}
	}
	return out, ""
}

// File is one document's original, or why it is not available.
type File struct {
	Slug   string
	Name   string
	MIME   string
	Data   []byte
	Size   int64
	Status string // "" ok; offline, timeout, error, not_found, no_file, too_big, busy
	State  string // for no_file: detached, missing, none
	Volume string // for detached
}

// File fetches the original of one krąg document through the bridge.
func (s *Service) File(b *Bundle, slug string) File {
	f := File{Slug: slug}
	if !b.Has(slug) {
		f.Status = "not_found"
		return f
	}
	select {
	case s.fileSlot <- struct{}{}:
		defer func() { <-s.fileSlot }()
	default:
		f.Status = "busy"
		return f
	}
	op, q, stat := s.send(b, mysloodsiewnia.OpKragFile, map[string]any{"doc_slug": slug, "max_bytes": FileCap})
	if stat != "" {
		f.Status = stat
		return f
	}
	done, ok := q.WaitFor(op.ID, s.fileWait)
	if !ok {
		f.Status = "timeout"
		return f
	}
	if done.State == mysloodsiewnia.OpFailed {
		f.Status = "error"
		return f
	}
	var res struct {
		Found bool `json:"found"`
		File  *struct {
			Name string `json:"name"`
			MIME string `json:"mime"`
			Size int64  `json:"size"`
			Data string `json:"data"`
		} `json:"file"`
		TooBig    int64  `json:"too_big"`
		FileState string `json:"file_state"`
		Volume    string `json:"volume"`
	}
	if json.Unmarshal(done.Result, &res) != nil {
		f.Status = "error"
		return f
	}
	switch {
	case !res.Found:
		f.Status = "not_found"
	case res.TooBig > 0:
		f.Status, f.Size = "too_big", res.TooBig
	case res.File == nil:
		f.Status, f.State, f.Volume = "no_file", res.FileState, res.Volume
	default:
		data, err := base64.StdEncoding.DecodeString(res.File.Data)
		if err != nil || int64(len(data)) > FileCap {
			f.Status = "error"
			return f
		}
		f.Name, f.MIME, f.Size, f.Data = res.File.Name, res.File.MIME, int64(len(data)), data
	}
	return f
}

// send enqueues a krąg op scoped to exactly the krąg's documents.
func (s *Service) send(b *Bundle, kind mysloodsiewnia.OpKind, args map[string]any) (*mysloodsiewnia.Op, *mysloodsiewnia.Queue, string) {
	if s.bridge == nil || s.bridge.Liveness() == nil || !s.bridge.Liveness().IsOnline() || s.bridge.BridgeQueue() == nil {
		return nil, nil, "offline"
	}
	raw, _ := json.Marshal(args)
	scopes := make([]string, 0, len(b.Docs))
	for _, d := range b.Docs {
		scopes = append(scopes, config.ScopePrefixDoc+d)
	}
	q := s.bridge.BridgeQueue()
	return q.EnqueueScoped(kind, raw, "krag:"+b.TokenID, scopes), q, ""
}

// Skill and Persona look an item up by slug within the krąg.
func (b *Bundle) Skill(slug string) (Skill, bool) {
	for _, s := range b.Skills {
		if s.Slug == slug {
			return s, true
		}
	}
	return Skill{}, false
}

// ParseItem splits "doc:slug" into ("doc", "slug").
func ParseItem(item string) (kind, slug string) {
	item = strings.TrimSpace(item)
	for _, p := range []string{config.ScopePrefixDoc, config.ScopePrefixSkill, config.ScopePrefixPersona} {
		if strings.HasPrefix(item, p) {
			return strings.TrimSuffix(p, ":"), strings.TrimSpace(item[len(p):])
		}
	}
	return "", ""
}
