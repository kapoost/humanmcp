package mysloodsiewnia

import (
	"strings"
	"testing"
	"time"
)

// Agent ma powiedzieć użytkownikowi, czemu dokumentu nie ma: Mac offline
// (od kiedy) albo odpięty dysk (który) — nie tylko „offline”.
func TestAvailabilityNamesTheCause(t *testing.T) {
	now := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	l := NewWith(30*time.Second, func() time.Time { return now })

	if got := l.Get().Availability(now); !strings.Contains(got, "offline") || !strings.Contains(got, "nie łączył się") {
		t.Errorf("bez heartbeatu: %q", got)
	}

	l.Update("abc", now, now, true)
	l.UpdateDisks([]Disk{{Name: "myslo", Mounted: false, Docs: 6625}, {Name: "backup", Mounted: true, Docs: 3}})
	got := l.Get().Availability(now)
	if !strings.Contains(got, "online") || !strings.Contains(got, "„myslo” jest odłączony: 6625") || strings.Contains(got, "backup") {
		t.Errorf("online z odpiętym dyskiem: %q", got)
	}

	later := now.Add(45 * time.Minute)
	l.now = func() time.Time { return later }
	if got := l.Get().Availability(later); !strings.Contains(got, "offline") || !strings.Contains(got, "15:00 UTC (45 min temu)") {
		t.Errorf("po zerwaniu: %q", got)
	}
}
