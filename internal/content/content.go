package content

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type AccessLevel string

const (
	AccessPublic  AccessLevel = "public"
	AccessMembers AccessLevel = "members"
	AccessLocked  AccessLevel = "locked"
)

type GateType string

const (
	GatePayment   GateType = "payment"
	GateChallenge GateType = "challenge"
	GateManual    GateType = "manual" // owner reviews + approves
	GateTime      GateType = "time"   // unlocks on a date
	GateTrade     GateType = "trade"  // future: peer exchange
)

type Piece struct {
	Slug        string      `json:"Slug"`
	Title       string      `json:"Title"`
	Type        string      `json:"Type"`
	Access      AccessLevel `json:"Access"`
	Gate        GateType    `json:"Gate"`
	Challenge   string      `json:"Challenge"`
	Answer      string      `json:"Answer"`
	License     string      `json:"License"` // LicenseType string
	PriceSats   int         `json:"PriceSats"`
	UnlockAfter time.Time   `json:"UnlockAfter"` // for time gate
	Tags        []string    `json:"Tags"`
	Published   time.Time   `json:"Published"`
	Description string      `json:"Description"`
	Body        string      `json:"Body"`
	Signature   string      `json:"Signature"` // Ed25519 signature (base64)
	FilePath    string      `json:"-"`
	// ExtraFrontmatter keeps frontmatter lines this package does not
	// understand (with any indented continuation lines), so a Save writes
	// them back instead of silently dropping them.
	ExtraFrontmatter []string `json:"-"`

	// v273 fields used by templates (best-effort: empty by default)
	FileRef      string            `json:"FileRef,omitempty"`
	ImageRef     string            `json:"ImageRef,omitempty"`
	Excerpt      string            `json:"Excerpt,omitempty"`
	Lang         string            `json:"Lang,omitempty"`
	OTSProof     string            `json:"OTSProof,omitempty"`
	Price        string            `json:"Price,omitempty"`
	Status       string            `json:"Status,omitempty"`
	BlobImageMap map[string]string `json:"BlobImageMap,omitempty"`
	Translations []string          `json:"Translations,omitempty"`
}

// IsUnlocked returns true if the piece is accessible without a gate
func (p *Piece) IsUnlocked() bool {
	if p.Access == AccessPublic {
		return true
	}
	if p.Gate == GateTime && !p.UnlockAfter.IsZero() && time.Now().After(p.UnlockAfter) {
		return true
	}
	return false
}

type Store struct {
	// mu guards pieces. The store is shared by HTTP handlers, MCP handlers
	// and the OTS poller, each on its own goroutine; without it a Save or
	// Load during another request's read is a fatal concurrent map access.
	mu     sync.RWMutex
	dir    string
	pieces map[string]*Piece
	cache  *Cache[[]*Piece] // TTL cache for List()
}

func NewStore(dir string) *Store {
	return &Store{
		dir:    dir,
		pieces: make(map[string]*Piece),
		cache:  NewCache[[]*Piece](5 * time.Second),
	}
}

// skipDirs — directories that have their own loaders (personas, skills)
var skipDirs = map[string]bool{
	"personas": true,
	"skills":   true,
}

func (s *Store) Load() error {
	// Build into a local map and swap under the lock, so the directory walk
	// does not hold it and readers never see a half-filled map.
	fresh := make(map[string]*Piece)
	err := filepath.WalkDir(s.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			// Skip directories managed by their own stores
			if skipDirs[d.Name()] && path != s.dir {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".md") {
			return nil
		}
		p, err := parsePiece(path)
		if err != nil {
			return nil
		}
		if p.Slug == "" {
			p.Slug = strings.TrimSuffix(filepath.Base(path), ".md")
		}
		if p.Type == "" {
			p.Type = "poem"
		}
		if p.Access == "" {
			p.Access = AccessPublic
		}
		if p.Published.IsZero() {
			p.Published = time.Now()
		}
		fresh[p.Slug] = p
		return nil
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.pieces = fresh
	s.mu.Unlock()
	return nil
}

func (s *Store) List(includeBody bool) []*Piece {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*Piece, 0, len(s.pieces))
	for _, p := range s.pieces {
		cp := *p
		if !includeBody && !cp.IsUnlocked() {
			cp.Body = ""
		}
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Published.After(out[j].Published)
	})
	return out
}

// Get and GetForEdit return copies: a caller that modifies the result must
// go through Save, and a background writer can never change a piece another
// request is in the middle of reading.
func (s *Store) Get(slug string, unlocked bool) (*Piece, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.pieces[slug]
	if !ok {
		return nil, fmt.Errorf("not found: %s", slug)
	}
	cp := *p
	if !p.IsUnlocked() && !unlocked {
		cp.Body = ""
	}
	return &cp, nil
}

func (s *Store) GetForEdit(slug string) (*Piece, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.pieces[slug]
	if !ok {
		return nil, fmt.Errorf("not found: %s", slug)
	}
	cp := *p
	return &cp, nil
}

func (s *Store) CheckAnswer(slug, answer string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.pieces[slug]
	if !ok || p.Gate != GateChallenge {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(p.Answer), strings.TrimSpace(answer))
}

func (s *Store) Save(p *Piece) error {
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		return err
	}
	if p.Published.IsZero() {
		p.Published = time.Now()
	}
	// An existing piece is rewritten where it lives (it may sit in a
	// subdirectory); only a new one goes to the top of the content dir.
	path := filepath.Join(s.dir, p.Slug+".md")
	s.mu.RLock()
	if cur, ok := s.pieces[p.Slug]; ok {
		if cur.FilePath != "" {
			path = cur.FilePath
		}
		// Edit handlers build the piece afresh from a form or JSON, which
		// cannot carry these lines; inherit them rather than drop them.
		if p.ExtraFrontmatter == nil {
			p.ExtraFrontmatter = cur.ExtraFrontmatter
		}
	}
	s.mu.RUnlock()
	p.FilePath = path

	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.WriteString(marshalFrontmatter(p))
	buf.WriteString("---\n\n")
	buf.WriteString(p.Body)

	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		return err
	}
	cp := *p
	s.mu.Lock()
	s.pieces[p.Slug] = &cp
	s.mu.Unlock()
	s.cache.Invalidate()
	return nil
}

func (s *Store) Delete(slug string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pieces[slug]
	if !ok {
		return fmt.Errorf("not found: %s", slug)
	}
	if err := os.Remove(p.FilePath); err != nil {
		return err
	}
	delete(s.pieces, slug)
	s.cache.Invalidate()
	return nil
}

func parsePiece(path string) (*Piece, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	p := &Piece{FilePath: path}
	var fmLines []string
	var bodyLines []string
	inFM := false
	fmDone := false
	lineNum := 0

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		lineNum++
		if lineNum == 1 && line == "---" {
			inFM = true
			continue
		}
		if inFM && line == "---" {
			inFM = false
			fmDone = true
			continue
		}
		if inFM {
			fmLines = append(fmLines, line)
		} else if fmDone {
			bodyLines = append(bodyLines, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	parseFrontmatter(fmLines, p)
	body := strings.Join(bodyLines, "\n")
	p.Body = strings.TrimPrefix(body, "\n")
	return p, nil
}
