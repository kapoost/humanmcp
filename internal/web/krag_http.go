package web

import (
	"fmt"
	"net/http"
)

// kragPage is what /krag/<anything> answers, always the same bytes: a krąg
// opens in an agent over MCP, not in a browser. It looks nothing up, so it
// confirms no guess — and no content ever sits behind a URL with the
// password in it (access logs, browser history, link previews).
const kragPage = `Kręgi otwiera się w agencie, nie w przeglądarce.

1. Dodaj do swojego klienta MCP serwer: https://%s/mcp
2. Napisz agentowi: „otwórz krąg narzędziem open_krag, hasło: <hasło, które dostałeś>”.

Agent dostanie spis zasobów i będzie pobierał je po jednym.
`

// handleKrag serves GET /krag/... — instructions only, for people who were
// given an old link.
func (h *Handler) handleKrag(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body := fmt.Sprintf(kragPage, h.cfg.Domain)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte(body))
}
