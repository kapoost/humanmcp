package web

import (
	"strings"
	"testing"
)

// /skills był publiczny i pokazywał pełną treść każdego skilla — także
// ścieżki, nazwy aplikacji Fly i polecenia — bez żadnego kodu.
func TestPublicSkillsPageHidesBodies(t *testing.T) {
	skills := []apiSkill{
		{Slug: "deploy-ops", Body: "fly deploy -a secret-app", Tags: []string{"owner-only"}},
		{Slug: "operational-safety-private", Body: "incident"},
		{Slug: "go-stack", Body: "team body"},
		{Slug: "operational-safety-public", Body: "public rules"},
	}
	guest := visibleSkills(skills, false)
	bySlug := map[string]apiSkill{}
	for _, s := range guest {
		bySlug[s.Slug] = s
	}
	for _, hidden := range []string{"deploy-ops", "operational-safety-private"} {
		if _, ok := bySlug[hidden]; ok {
			t.Errorf("%s widoczny dla gościa", hidden)
		}
	}
	if bySlug["go-stack"].Body != "" {
		t.Error("treść zwykłego skilla widoczna bez kodu sesji")
	}
	if bySlug["operational-safety-public"].Body != "public rules" {
		t.Error("skill -public stracił treść")
	}
	if len(visibleSkills(skills, true)) != len(skills) || skills[2].Body != "team body" {
		t.Error("właściciel nie widzi wszystkiego albo lista źródłowa została zmieniona")
	}
}

func TestSlugifyTransliteratesPolish(t *testing.T) {
	for in, want := range map[string]string{
		"Suma człowieczeństwa":  "suma-czlowieczenstwa",
		"Z pamiętnika młodego":  "z-pamietnika-mlodego",
		"Żółć gęślą jaźń":       "zolc-gesla-jazn",
		"plain ascii, 2 words!": "plain-ascii-2-words",
	} {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, chcę %q", in, got, want)
		}
	}
	if !strings.HasPrefix(slugify("łódź"), "lodz") {
		t.Error("łódź")
	}
}
