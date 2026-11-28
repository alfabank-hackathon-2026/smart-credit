package origination

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	gen "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/origination"
)

type remoteResponse struct {
	status  int
	data    []byte
	headers http.Header
}

func (s *Service) remote(ctx context.Context, path string, body any, key, etag string, limit int64) (remoteResponse, error) {
	var response remoteResponse
	raw, err := json.Marshal(body)
	if err != nil {
		return response, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.agentURL+"/internal/agent/partner-invitations/"+path, bytes.NewReader(raw))
	if err != nil {
		return response, err
	}
	token, err := s.signer.Token()
	if err != nil {
		return response, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return response, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return response, problem{503, "INVALID_PARTNER_RESPONSE"}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if res.StatusCode >= 400 && res.StatusCode < 500 {
			var p struct{ Code string }
			_ = json.Unmarshal(data, &p)
			if p.Code == "" {
				p.Code = "PARTNER_REQUEST_REJECTED"
			}
			return response, problem{res.StatusCode, p.Code}
		}
		return response, unavailable
	}
	return remoteResponse{res.StatusCode, data, res.Header}, nil
}

func sendRemote(w http.ResponseWriter, r *http.Request, res remoteResponse, err error) {
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if etag := res.headers.Get("ETag"); etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.WriteHeader(res.status)
	_, _ = w.Write(res.data)
}

func (s *Service) ResolveBorrowerInvitation(w http.ResponseWriter, r *http.Request, p gen.ResolveBorrowerInvitationParams) {
	var in api.ResolveInvitation
	if readJSON(r, &in) != nil || p.IdempotencyKey == uuid.Nil {
		fail(w, r, invalid)
		return
	}
	b, err := s.borrower(r.Context(), actor(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	res, err := s.remote(r.Context(), "resolve", api.InternalResolve{Borrower: b, InvitationToken: in.InvitationToken}, p.IdempotencyKey.String(), "", 1<<20)
	sendRemote(w, r, res, err)
}

func (s *Service) GetBorrowerInvitation(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	b, err := s.borrower(r.Context(), actor(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	res, err := s.remote(r.Context(), id.String()+"/review", api.InternalReviewRequest{Borrower: b}, "", "", 1<<20)
	sendRemote(w, r, res, err)
}

func (s *Service) DecideBorrowerInvitation(w http.ResponseWriter, r *http.Request, id uuid.UUID, p gen.DecideBorrowerInvitationParams) {
	var in api.ReviewDecision
	if readJSON(r, &in) != nil || p.IdempotencyKey == uuid.Nil {
		fail(w, r, invalid)
		return
	}
	b, err := s.borrower(r.Context(), actor(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	res, err := s.remote(r.Context(), id.String()+"/decision", api.InternalDecision{Borrower: b, Decision: in}, p.IdempotencyKey.String(), p.IfMatch, 1<<20)
	sendRemote(w, r, res, err)
}

func (s *Service) review(ctx context.Context, id uuid.UUID, b api.VerifiedBorrower) (api.BorrowerReview, error) {
	var view api.BorrowerReview
	res, err := s.remote(ctx, id.String()+"/review", api.InternalReviewRequest{Borrower: b}, "", "", 1<<20)
	if err == nil {
		err = json.Unmarshal(res.data, &view)
	}
	return view, err
}

func (s *Service) file(ctx context.Context, invitation, document uuid.UUID, b api.VerifiedBorrower, version int64) ([]byte, error) {
	res, err := s.remote(ctx, invitation.String()+"/documents/"+document.String()+"/content", api.InternalFileRequest{Borrower: b, DossierVersion: version}, "", "", documentdelivery.MaxSize)
	return res.data, err
}

func (s *Service) DownloadBorrowerInvitationFile(w http.ResponseWriter, r *http.Request, id, doc uuid.UUID) {
	b, err := s.borrower(r.Context(), actor(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	view, err := s.review(r.Context(), id, b)
	if err != nil {
		fail(w, r, err)
		return
	}
	for _, meta := range view.Dossier.Documents {
		if meta.Id != doc {
			continue
		}
		data, err := s.file(r.Context(), id, doc, b, view.Dossier.Version)
		if err != nil {
			fail(w, r, err)
			return
		}
		if !matchesPDF(meta, data) {
			fail(w, r, problem{503, "INVALID_DOCUMENT"})
			return
		}
		documentdelivery.Headers(w, meta.FileName, data, "application/pdf", documentdelivery.Download(r.Context()))
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		http.ServeContent(w, r, "document.pdf", time.Time{}, bytes.NewReader(data))
		return
	}
	fail(w, r, missing)
}
