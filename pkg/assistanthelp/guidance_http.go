package assistanthelp

import (
	"context"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantrpc"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

type ClientOffer struct {
	ID        string
	Version   int64
	Amount    int64
	ExpiresAt time.Time
}

type PurchaseRequest struct {
	Version     int64          `json:"version"`
	OfferID     string         `json:"offer_id"`
	Description string         `json:"description,omitempty"`
	Budget      *CoverageInput `json:"budget,omitempty"`
}

type PurchaseSuggestion struct {
	Total       *int64 `json:"total_kopecks,omitempty"`
	RequiredNow *int64 `json:"required_now_kopecks,omitempty"`
}

func ServePurchase(w http.ResponseWriter, r *http.Request, target string, check func(context.Context) error, load func(context.Context) (ClientOffer, error)) {
	if r.Method != http.MethodPost {
		httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
		return
	}
	var input PurchaseRequest
	if readAssistantJSON(w, r, &input) != nil || input.Version < 1 || !validOfferID(input.OfferID) {
		httpjson.Problem(w, 400, "INVALID_GUIDANCE_REQUEST")
		return
	}
	input.Description = strings.TrimSpace(input.Description)
	if (input.Description == "") == (input.Budget == nil) || utf8.RuneCountInString(input.Description) > 600 {
		httpjson.Problem(w, 400, "INVALID_GUIDANCE_REQUEST")
		return
	}
	if !authorizeSource(w, r, check) {
		return
	}
	offer, err := load(r.Context())
	if err != nil {
		sourceProblem(w, err, "OFFER_NOT_AVAILABLE")
		return
	}
	if offer.ID != input.OfferID || offer.Version != input.Version || !offer.ExpiresAt.After(time.Now()) {
		httpjson.Problem(w, 409, "CONTEXT_STALE")
		return
	}
	var result any
	if input.Budget != nil {
		coverage, err := calculateCoverage(offer.Amount, *input.Budget)
		if err != nil {
			httpjson.Problem(w, 422, err.Error())
			return
		}
		result = struct {
			Coverage Coverage `json:"coverage"`
			Source   string   `json:"source"`
		}{coverage, sourceRules}
	} else {
		suggestion, source := parsePurchase(input.Description).suggest(r.Context(), target)
		result = struct {
			Suggestion PurchaseSuggestion `json:"suggestion"`
			Source     string             `json:"source"`
		}{suggestion, source}
	}
	if !authorizeSource(w, r, check) {
		return
	}
	latest, err := load(r.Context())
	if err != nil {
		sourceProblem(w, err, "OFFER_NOT_AVAILABLE")
		return
	}
	if latest != offer || !latest.ExpiresAt.After(time.Now()) {
		httpjson.Problem(w, 409, "CONTEXT_STALE")
		return
	}
	if !authorizeSource(w, r, check) {
		return
	}
	httpjson.Write(w, 200, result)
}

type AnalystSnapshot struct {
	Version    int64
	Generation int64
	Input      AnalystInput
}

func ServeRecommendation(w http.ResponseWriter, r *http.Request, target string, check func(context.Context) error, load func(context.Context) (AnalystSnapshot, error)) {
	if r.Method != http.MethodPost {
		httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
		return
	}
	var input struct {
		Version int64 `json:"version"`
	}
	if readAssistantJSON(w, r, &input) != nil || input.Version < 1 {
		httpjson.Problem(w, 400, "INVALID_GUIDANCE_REQUEST")
		return
	}
	if !authorizeSource(w, r, check) {
		return
	}
	s, err := load(r.Context())
	if err != nil {
		sourceProblem(w, err, "APPLICATION_NOT_FOUND")
		return
	}
	if s.Version != input.Version || s.Input.Status != statusManualReview && s.Input.Status != statusNeedsInfo {
		httpjson.Problem(w, 409, "CONTEXT_STALE")
		return
	}
	rec, choices := adviseAnalyst(s.Input, time.Now())
	if len(choices) > 1 {
		options := &pb.GuideOptions{Priority: s.Input.Preferences.Priority}
		for _, c := range choices {
			if c.Schedule.TermMonths < math.MinInt32 || c.Schedule.TermMonths > math.MaxInt32 {
				httpjson.Problem(w, http.StatusConflict, "CONTEXT_STALE")
				return
			}
			options.Candidates = append(options.Candidates, &pb.GuideOption{
				Id: c.ID, AmountKopecks: c.Schedule.AmountKopecks, TermMonths: int32(c.Schedule.TermMonths),
				PaymentKopecks: c.Schedule.PaymentKopecks, TotalPaymentKopecks: c.Schedule.TotalPaymentKopecks,
				UncoveredKopecks: c.UncoveredNeedKopecks,
			})
		}
		response := callGuide(r.Context(), target, &pb.GuideRequest{Task: &pb.GuideRequest_Options{Options: options}})
		if i := slices.IndexFunc(choices, func(c assessment.Candidate) bool { return c.ID == response.GetCandidateId() }); i >= 0 && response.GetModelVersion() == sourceRules {
			rec = withCandidate(rec, s.Input, choices[i])
			rec.Source = sourceRules
		}
	}
	if rec.CandidateID != "" {
		now := time.Now()
		if !s.Input.Result.ValidUntil.After(now) || !slices.ContainsFunc(choices, func(c assessment.Candidate) bool {
			return c.ID == rec.CandidateID && c.ValidUntil.After(now)
		}) {
			httpjson.Problem(w, 409, "CONTEXT_STALE")
			return
		}
	}
	if !authorizeSource(w, r, check) {
		return
	}
	latest, err := load(r.Context())
	if err != nil {
		sourceProblem(w, err, "APPLICATION_NOT_FOUND")
		return
	}
	if latest.Version != s.Version || latest.Generation != s.Generation ||
		latest.Input.Status != s.Input.Status || latest.Input.OpenRequestID != s.Input.OpenRequestID ||
		assessmentRevision(latest) != assessmentRevision(s) {
		httpjson.Problem(w, 409, "CONTEXT_STALE")
		return
	}
	if !authorizeSource(w, r, check) {
		return
	}
	httpjson.Write(w, 200, rec)
}

func assessmentRevision(s AnalystSnapshot) string {
	if s.Input.Result != nil {
		return s.Input.Result.ID
	}
	return ""
}

func callGuide(ctx context.Context, target string, req *pb.GuideRequest) *pb.GuideResponse {
	if target == "" {
		return nil
	}
	conn, err := assistantrpc.Dial(target)
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout())
	defer cancel()
	answer, err := pb.NewAssistantHelpServiceClient(conn).Guide(ctx, req)
	if err != nil {
		return nil
	}
	return answer
}

func validOfferID(id string) bool {
	value, err := uuid.Parse(id)
	return err == nil && value != uuid.Nil && value.String() == id
}
