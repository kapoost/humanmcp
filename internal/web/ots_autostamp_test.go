package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/kapoost/humanmcp-go/internal/auth"
	"github.com/kapoost/humanmcp-go/internal/config"
	"github.com/kapoost/humanmcp-go/internal/content"
)

// Pieces published through /new never got an OTS proof and sat at
// "not yet timestamped" until someone called POST /timestamp by hand.
// The poller must now stamp them, and only them.
func TestStampUnstampedOTS(t *testing.T) {
	var calls atomic.Int32
	cal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte{0x00, 0x83, 0xdf, 0xe3, 0x0d, 0x2e, 0xf9, 0x0c, 0x8e, 0x01, 0x00})
	}))
	defer cal.Close()
	saved := defaultCalendars
	defaultCalendars = []string{cal.URL}
	defer func() { defaultCalendars = saved }()

	dir := t.TempDir()
	store := content.NewStore(dir)
	h := NewHandler(&config.Config{ContentDir: dir}, store, auth.New(""))

	for _, p := range []*content.Piece{
		{Slug: "fresh", Title: "fresh", Body: "b", Signature: "sig"},
		{Slug: "done", Title: "done", Body: "b", Signature: "sig", OTSProof: "AAAA"},
		{Slug: "unsigned", Title: "unsigned", Body: "b"},
	} {
		if err := store.Save(p); err != nil {
			t.Fatal(err)
		}
	}

	stamped, errs := h.stampUnstampedOTS(context.Background())
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if stamped != 1 || calls.Load() != 1 {
		t.Fatalf("want exactly the fresh piece stamped once, got stamped=%d calendar calls=%d", stamped, calls.Load())
	}
	get := func(slug string) *content.Piece {
		store.Load()
		p, err := store.GetForEdit(slug)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if get("fresh").OTSProof == "" {
		t.Error("fresh piece has no proof after the sweep")
	}
	if get("done").OTSProof != "AAAA" {
		t.Error("an existing proof was overwritten")
	}
	if get("unsigned").OTSProof != "" {
		t.Error("an unsigned piece was stamped")
	}
	if get("fresh").Signature != "sig" {
		t.Error("stamping must not touch the signature")
	}
}

// An owner edit saved while the calendars are still answering must survive:
// the poller may not write its stale copy (old body + proof for the old
// digest) over it.
func TestStampUnstampedOTSKeepsConcurrentEdit(t *testing.T) {
	dir := t.TempDir()
	store := content.NewStore(dir)
	h := NewHandler(&config.Config{ContentDir: dir}, store, auth.New(""))
	if err := store.Save(&content.Piece{Slug: "x", Title: "x", Body: "old", Signature: "sig"}); err != nil {
		t.Fatal(err)
	}

	cal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The owner saves an edit while the calendar is answering.
		p, _ := store.GetForEdit("x")
		p.Body = "edited"
		if err := store.Save(p); err != nil {
			t.Error(err)
		}
		w.Write([]byte{0x00, 0x83, 0xdf, 0xe3, 0x0d, 0x2e, 0xf9, 0x0c, 0x8e, 0x01, 0x00})
	}))
	defer cal.Close()
	saved := defaultCalendars
	defaultCalendars = []string{cal.URL}
	defer func() { defaultCalendars = saved }()

	if stamped, _ := h.stampUnstampedOTS(context.Background()); stamped != 0 {
		t.Errorf("stamped a piece whose content changed under it")
	}
	store.Load()
	p, _ := store.GetForEdit("x")
	if p.Body != "edited" {
		t.Fatalf("owner edit lost: body is %q", p.Body)
	}
	if p.OTSProof != "" {
		t.Error("proof for the old digest was attached to the edited piece")
	}
}
