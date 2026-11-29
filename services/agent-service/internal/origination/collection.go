package origination

import (
	"io"
	"net/http"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
)

// Keep assignment/activity/membership locks through the actual response commit.
// The client service still verifies the genuine agent JWT and its own grant.
func (h *Handler) proxyCollection(w http.ResponseWriter, r *http.Request) {
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpjson.Problem(w, 503, "SERVICE_UNAVAILABLE")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	c := &call{Request: r, ctx: r.Context(), tx: tx}
	if err = c.identify(false); err != nil {
		h.writeError(w, r, err)
		return
	}
	if err = c.authorizeCase(); err != nil {
		h.writeError(w, r, err)
		return
	}
	if c.kase.Status != partner.CaseStatusLINKED || c.kase.AssignedAgentId == nil || *c.kase.AssignedAgentId != c.actor {
		h.writeError(w, r, missing)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, h.clientURL+r.URL.Path, http.MaxBytesReader(w, r.Body, 6<<20)) // #nosec G704 -- Destination origin comes only from trusted service configuration; request data cannot change its host.
	if err != nil {
		h.writeError(w, r, unavailable)
		return
	}
	for _, name := range []string{"Authorization", "Content-Type", "Idempotency-Key", "If-Match"} {
		req.Header.Set(name, r.Header.Get(name))
	}
	res, err := h.client.Do(req) // #nosec G704 -- Destination origin comes only from trusted service configuration; request data cannot change its host.
	if err != nil {
		h.writeError(w, r, unavailable)
		return
	}
	defer res.Body.Close()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(res.Body, 256<<10))
}
