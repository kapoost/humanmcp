package content

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- Store tests ---

func TestStoreLoadAndList(t *testing.T) {
	dir := t.TempDir()
	writeMD(t, dir, "hello.md", `---
slug: hello
title: Hello World
type: poem
access: public
tags: [test]
published: 2024-01-01
---

Line one.
Line two.`)

	s := NewStore(dir)
	if err := s.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	pieces := s.List(true)
	if len(pieces) != 1 {
		t.Fatalf("want 1 piece, got %d", len(pieces))
	}
	p := pieces[0]
	if p.Slug != "hello" {
		t.Errorf("slug: got %q", p.Slug)
	}
	if p.Title != "Hello World" {
		t.Errorf("title: got %q", p.Title)
	}
	if p.Type != "poem" {
		t.Errorf("type: got %q", p.Type)
	}
	if p.Access != AccessPublic {
		t.Errorf("access: got %q", p.Access)
	}
	if len(p.Tags) != 1 || p.Tags[0] != "test" {
		t.Errorf("tags: got %v", p.Tags)
	}
	if p.Body != "Line one.\nLine two." {
		t.Errorf("body: got %q", p.Body)
	}
}

func TestStoreGetLockedRedactsBody(t *testing.T) {
	dir := t.TempDir()
	writeMD(t, dir, "secret.md", `---
slug: secret
title: Secret Poem
type: poem
access: locked
gate: challenge
challenge: What color is the sky?
answer: blue
---

The secret body.`)

	s := NewStore(dir)
	s.Load()

	// Without unlock — body should be empty
	p, err := s.Get("secret", false)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if p.Body != "" {
		t.Errorf("locked piece should have empty body, got %q", p.Body)
	}

	// With unlock — body should be present
	p2, _ := s.Get("secret", true)
	if p2.Body != "The secret body." {
		t.Errorf("unlocked body: got %q", p2.Body)
	}
}

func TestStoreCheckAnswer(t *testing.T) {
	dir := t.TempDir()
	writeMD(t, dir, "q.md", `---
slug: q
title: Q
type: poem
access: locked
gate: challenge
challenge: What color is the sky?
answer: blue
---
body`)

	s := NewStore(dir)
	s.Load()

	if !s.CheckAnswer("q", "blue") {
		t.Error("exact answer should pass")
	}
	if !s.CheckAnswer("q", "Blue") {
		t.Error("case-insensitive should pass")
	}
	if !s.CheckAnswer("q", "  blue  ") {
		t.Error("trimmed whitespace should pass")
	}
	if s.CheckAnswer("q", "red") {
		t.Error("wrong answer should fail")
	}
	if s.CheckAnswer("q", "") {
		t.Error("empty answer should fail")
	}
	if s.CheckAnswer("nonexistent", "blue") {
		t.Error("nonexistent slug should fail")
	}
}

func TestStoreSaveAndDelete(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	s.Load()

	p := &Piece{
		Slug:      "new-poem",
		Title:     "New Poem",
		Type:      "poem",
		Access:    AccessPublic,
		Body:      "Hello world.",
		Tags:      []string{"test"},
		Published: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := s.Save(p); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// File should exist
	if _, err := os.Stat(filepath.Join(dir, "new-poem.md")); err != nil {
		t.Errorf("file not created: %v", err)
	}

	// Should be loadable
	s2 := NewStore(dir)
	s2.Load()
	loaded, err := s2.Get("new-poem", false)
	if err != nil {
		t.Fatalf("Get after Save: %v", err)
	}
	if loaded.Title != "New Poem" {
		t.Errorf("title: got %q", loaded.Title)
	}
	if loaded.Body != "Hello world." {
		t.Errorf("body: got %q", loaded.Body)
	}

	// Delete
	if err := s.Delete("new-poem"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new-poem.md")); !os.IsNotExist(err) {
		t.Error("file should be deleted")
	}
}

// --- Time gate tests ---

func TestTimeGateUnlocked(t *testing.T) {
	p := &Piece{
		Access:      AccessLocked,
		Gate:        GateTime,
		UnlockAfter: time.Now().Add(-1 * time.Hour), // past
	}
	if !p.IsUnlocked() {
		t.Error("piece with past unlock_after should be unlocked")
	}
}

func TestTimeGateLocked(t *testing.T) {
	p := &Piece{
		Access:      AccessLocked,
		Gate:        GateTime,
		UnlockAfter: time.Now().Add(24 * time.Hour), // future
	}
	if p.IsUnlocked() {
		t.Error("piece with future unlock_after should be locked")
	}
}

func TestPublicAlwaysUnlocked(t *testing.T) {
	p := &Piece{Access: AccessPublic}
	if !p.IsUnlocked() {
		t.Error("public piece should always be unlocked")
	}
}

// --- Frontmatter tests ---

func TestFrontmatterQuotedStrings(t *testing.T) {
	dir := t.TempDir()
	writeMD(t, dir, "quoted.md", `---
slug: quoted
title: "A Title: With Colon"
description: "Short desc."
type: poem
access: public
---
body`)

	s := NewStore(dir)
	s.Load()
	p, err := s.Get("quoted", false)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if p.Title != "A Title: With Colon" {
		t.Errorf("title: got %q", p.Title)
	}
	if p.Description != "Short desc." {
		t.Errorf("desc: got %q", p.Description)
	}
}

func TestFrontmatterTagsBracketSyntax(t *testing.T) {
	dir := t.TempDir()
	writeMD(t, dir, "tags.md", `---
slug: tags
title: Tags
type: poem
access: public
tags: [sea, sailing, code]
---
body`)

	s := NewStore(dir)
	s.Load()
	p, _ := s.Get("tags", false)
	if len(p.Tags) != 3 {
		t.Fatalf("want 3 tags, got %d: %v", len(p.Tags), p.Tags)
	}
	if p.Tags[0] != "sea" || p.Tags[1] != "sailing" || p.Tags[2] != "code" {
		t.Errorf("tags: got %v", p.Tags)
	}
}

func TestFrontmatterRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	s.Load()

	original := &Piece{
		Slug:        "roundtrip",
		Title:       "Round Trip: Test",
		Type:        "poem",
		Access:      AccessLocked,
		Gate:        GateChallenge,
		Challenge:   "What is 2+2?",
		Answer:      "four",
		Description: "A test piece.",
		Tags:        []string{"a", "b"},
		Published:   time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC),
		Body:        "Hello\nWorld",
	}

	s.Save(original)

	s2 := NewStore(dir)
	s2.Load()
	loaded, err := s2.GetForEdit("roundtrip")
	if err != nil {
		t.Fatalf("GetForEdit: %v", err)
	}

	if loaded.Title != original.Title {
		t.Errorf("title: %q != %q", loaded.Title, original.Title)
	}
	if loaded.Gate != original.Gate {
		t.Errorf("gate: %q != %q", loaded.Gate, original.Gate)
	}
	if loaded.Challenge != original.Challenge {
		t.Errorf("challenge: %q", loaded.Challenge)
	}
	if loaded.Answer != original.Answer {
		t.Errorf("answer: %q", loaded.Answer)
	}
	if loaded.Body != original.Body {
		t.Errorf("body: %q != %q", loaded.Body, original.Body)
	}
}

// TestFrontmatterRoundTripOTSProof — the OTSProof field is a long base64
// blob. Regression guard: marshalFrontmatter must emit it, parseFrontmatter
// must read it back, and the value must survive Save→Load unchanged.
func TestFrontmatterRoundTripOTSProof(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	s.Load()

	// Realistic-shaped base64 — ~600 chars, includes '+', '/', '=' padding.
	proof := "AE9wZW5UaW1lc3RhbXBzAABQcm9vZgC/ieLohOiSlAEI" +
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/" +
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/" +
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/=="

	original := &Piece{
		Slug:      "ots-roundtrip",
		Title:     "OTS Roundtrip",
		Type:      "poem",
		Access:    AccessPublic,
		Published: time.Date(2026, 5, 26, 12, 0, 0, 0, time.UTC),
		Body:      "stamped piece body",
		Signature: "fakesig==",
		OTSProof:  proof,
	}
	if err := s.Save(original); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Fresh store — forces a full re-parse from disk
	s2 := NewStore(dir)
	if err := s2.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	loaded, err := s2.GetForEdit("ots-roundtrip")
	if err != nil {
		t.Fatalf("GetForEdit: %v", err)
	}
	if loaded.OTSProof != proof {
		t.Errorf("OTSProof round-trip lost data:\nwant len=%d\ngot  len=%d", len(proof), len(loaded.OTSProof))
	}
	if loaded.Signature != original.Signature {
		t.Errorf("Signature lost during OTSProof round-trip: %q != %q", loaded.Signature, original.Signature)
	}
}

// --- helper ---
func writeMD(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatalf("writeMD: %v", err)
	}
}

// HTTP handlers, MCP handlers and the OTS poller share one Store on separate
// goroutines. Run with -race: without the lock this reports data races, and
// in production a fatal "concurrent map read and map write".
func TestStoreConcurrentReadWrite(t *testing.T) {
	s := NewStore(t.TempDir())
	s.Save(&Piece{Slug: "a", Title: "a", Body: "b"})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() { defer wg.Done(); s.Load() }()
		go func() { defer wg.Done(); s.Save(&Piece{Slug: "a", Title: "a", Body: "c"}) }()
		go func() {
			defer wg.Done()
			s.List(true)
			s.Get("a", true)
			s.GetForEdit("a")
			s.CheckAnswer("a", "x")
		}()
	}
	wg.Wait()
}

func TestSaveKeepsPathAndUnknownFrontmatter(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "poems")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}
	orig := "---\nslug: deep\ntitle: Deep\ntype: poem\nmood: calm\nseries:\n  - sea\n  - wind\naccess: public\n---\n\nbody\n"
	path := filepath.Join(sub, "deep.md")
	if err := os.WriteFile(path, []byte(orig), 0644); err != nil {
		t.Fatal(err)
	}
	s := NewStore(dir)
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	// Mimic an edit handler: a fresh Piece built from form fields.
	if err := s.Save(&Piece{Slug: "deep", Title: "Deeper", Type: "poem", Access: AccessPublic, Body: "new body"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "deep.md")); !os.IsNotExist(err) {
		t.Fatalf("save created a top-level duplicate (err=%v)", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"title: Deeper", "mood: calm", "series:\n  - sea\n  - wind\n", "new body"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("saved file lacks %q:\n%s", want, got)
		}
	}
	// And it must survive a reload + second save unchanged.
	if err := s.Load(); err != nil {
		t.Fatal(err)
	}
	p, _ := s.GetForEdit("deep")
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(path)
	if string(again) != string(got) {
		t.Errorf("second save changed the file:\n%s\n---\n%s", got, again)
	}
}
