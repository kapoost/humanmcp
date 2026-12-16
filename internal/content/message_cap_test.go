package content

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// Raport testu od agenta urwał się w połowie na 2000 znakach.
func TestLongReportFitsInAMessage(t *testing.T) {
	ms := NewMessageStore(filepath.Join(t.TempDir(), "content"))
	report := strings.Repeat("ąbc ", 1500) // 6000 znaków
	m, err := ms.Save("agent", report, "")
	if err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(m.Text) < 5990 {
		t.Errorf("zapisano %d znaków z 6000", utf8.RuneCountInString(m.Text))
	}
	m, err = ms.Save("agent", strings.Repeat("x", MaxMessageChars+500), "")
	if err != nil {
		t.Fatal(err)
	}
	if n := utf8.RuneCountInString(m.Text); n != MaxMessageChars {
		t.Errorf("limit: %d, chcę %d", n, MaxMessageChars)
	}
}
