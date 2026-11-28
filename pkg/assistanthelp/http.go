package assistanthelp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

type SelectionRequest struct {
	ContextID        string                `json:"context_id"`
	SourceRevision   string                `json:"source_revision"`
	CatalogVersion   string                `json:"catalog_version"`
	Mode             string                `json:"mode"`
	Detail           string                `json:"detail"`
	TargetIDs        []string              `json:"target_ids"`
	Question         string                `json:"question"`
	UntrustedScreen  *pb.ScreenObservation `json:"untrusted_screen,omitempty"`
	UntrustedHistory []*pb.DialogueMessage `json:"untrusted_history,omitempty"`
}

func ServeHTTP(w http.ResponseWriter, r *http.Request, target string, audience pb.Audience, check func(context.Context) error, load func(context.Context, HelpScope) (View, error)) {
	m := httpMeasurements{started: time.Now(), audience: audience, mode: "CONTEXT"}
	defer m.finish(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	input, topics, decision, ok := readHelpSelection(w, r, &m)
	if !ok {
		return
	}
	projection := r.URL.Query().Get("projection")
	scope := helpScope(input, topics, projection, r.Method, decision)
	if isFinancialSourceReview(input, audience, decision, topics) {
		scope = financialSourceScope(input)
		topics = nil
	}
	if scope.needsClarification(input, topics, projection, decision) {
		decision = decisionClarify
	}
	if !authorizeSource(w, r, check) {
		return
	}
	started := time.Now()
	v, err := load(r.Context(), scope)
	m.record("context_load", started)
	if err != nil {
		sourceProblem(w, err, "APPLICATION_NOT_FOUND")
		return
	}
	fingerprint := viewFingerprint(v, audience)
	c := selectedAdviceContext(v, audience, time.Now().UTC(), topics, input.TargetIDs)
	if r.Method == http.MethodGet {
		// A context read supplies version binding and a permitted target picker.
		// Statements, documents, screen values and evidence belong to the selected POST.
		c = pickerContext(c, scope, v)
		data, e := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}).Marshal(c)
		if e != nil {
			httpjson.Problem(w, 500, "INTERNAL_ERROR")
			return
		}
		if !authorizeSource(w, r, check) {
			return
		}
		m.headers(w)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
		return
	}
	workflow := isWorkflowSelection(input.Mode, input.Question, input.TargetIDs)
	req := input.prepareRequest(w, c, &v, scope, topics, decision, workflow)
	if req == nil {
		return
	}
	started = time.Now()
	var answer *pb.HelpResponse
	switch {
	case isLocalHelpDecision(decision):
		answer = localHelpDecision(req, decision)
		m.record("trusted_answer", started)
	case len(topics) > 0:
		answer, err = advisorAnswer(req, v, topics, time.Now().UTC())
		if err != nil {
			httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
			return
		}
		m.record("trusted_answer", started)
	case workflow:
		req.Mode, req.Question = pb.HelpMode_HELP_MODE_NEXT_STEP, ""
		answer, err = Fallback(req, pb.FallbackReason_FALLBACK_REASON_NONE, time.Now().UTC())
		m.record("trusted_answer", started)
	default:
		answer, err = Call(r.Context(), target, req)
		m.record("model_roundtrip", started)
	}
	if err != nil {
		if errors.Is(err, ErrModelBusy) {
			w.Header().Set("Retry-After", "2")
			httpjson.Problem(w, 503, "HELP_QUEUE_FULL")
			return
		}
		if errors.Is(err, ErrModelRejected) {
			httpjson.Problem(w, 502, "HELP_INVALID_MODEL_OUTPUT")
			return
		}
		code := "HELP_INCOMPATIBLE"
		if errors.Is(err, ErrExpired) {
			code = "CONTEXT_STALE"
		}
		if errors.Is(err, ErrIncompatible) {
			code = "UNSUPPORTED_CATALOG_VERSION"
		}
		httpjson.Problem(w, 409, code)
		return
	}
	started = time.Now()
	if !authorizeSource(w, r, check) {
		return
	}
	latest, err := load(r.Context(), scope)
	m.record("recheck", started)
	if err != nil {
		sourceProblem(w, err, "APPLICATION_NOT_FOUND")
		return
	}
	if viewID(latest, audience) != input.ContextID || viewFingerprint(latest, audience) != fingerprint || !req.Context.ValidUntil.AsTime().After(time.Now()) {
		httpjson.Problem(w, 409, "CONTEXT_STALE")
		return
	}
	started = time.Now()
	data, err := (protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}).Marshal(answer)
	m.record("encode", started)
	if err != nil {
		httpjson.Problem(w, 500, "INTERNAL_ERROR")
		return
	}
	if !authorizeSource(w, r, check) {
		return
	}
	m.headers(w)
	w.Header().Set("Content-Type", "application/json")
	started = time.Now()
	_, _ = w.Write(data)
	m.record("http_write", started)
}

func (s HelpScope) needsClarification(input SelectionRequest, topics []adviceTopic, projection, decision string) bool {
	return input.Mode == modeQuestion && decision != decisionDeny && decision != decisionDefinition && len(topics) == 0 && !s.Events && !s.Financial && !s.Decision && !s.Workflow && !s.Requirements && projection != string(statusAdvice)
}

func (input SelectionRequest) prepareRequest(w http.ResponseWriter, c *pb.HelpContext, v *View, scope HelpScope, topics []adviceTopic, decision string, workflow bool) *pb.HelpRequest {
	if input.ContextID != c.ContextId || input.SourceRevision != c.SourceRevision || c.Freshness == pb.Freshness_FRESHNESS_STALE && !workflow && len(topics) == 0 && decision != decisionDeny && decision != decisionClarify {
		httpjson.Problem(w, 409, "CONTEXT_STALE")
		return nil
	}
	if workflow {
		// Navigation needs the current case and permissions. Calculation expiry and a large
		// archive of unrelated documents must not prevent reading a live workflow step.
		if c.Freshness == pb.Freshness_FRESHNESS_STALE {
			v.Public, v.Checks, v.Risk = nil, nil, nil
			c = Context(*v, c.Audience, time.Now().UTC())
			c.ContextId = input.ContextID
		}
		keepWorkflowContext(c)
	}
	req := &pb.HelpRequest{RequestId: uuid.NewString(), Context: c, Mode: pb.HelpMode(pb.HelpMode_value["HELP_MODE_"+input.Mode]), Detail: pb.Detail(pb.Detail_value["DETAIL_"+input.Detail]), Locale: "ru-RU", TargetIds: input.TargetIDs, Question: input.Question, UntrustedScreen: input.UntrustedScreen, UntrustedHistory: input.UntrustedHistory}
	if err := validateUntrustedContext(req); err != nil && (scope.Workflow || v.SnapshotKey == "") {
		httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
		return nil
	}
	req.UntrustedScreen, req.UntrustedHistory = nil, nil
	if len(topics) == 0 && Validate(req, time.Now().UTC()) != nil {
		httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
		return nil
	}
	return req
}

func readHelpSelection(w http.ResponseWriter, r *http.Request, m *httpMeasurements) (SelectionRequest, []adviceTopic, string, bool) {
	var input SelectionRequest
	query, err := url.ParseQuery(r.URL.RawQuery)
	projection := query.Get("projection")
	if err != nil || len(query) > 1 || len(query) == 1 && len(query["projection"]) != 1 || !slices.Contains([]string{"", string(statusAdvice), "metadata", targetRequirements, "options", "changes", targetAssessment}, projection) || r.Method == http.MethodPost && projection != "" && projection != string(statusAdvice) {
		httpjson.Problem(w, 400, "INVALID_HELP_PROJECTION")
		return input, nil, decisionInvalid, false
	}
	var topics []adviceTopic
	decision := decisionAccept
	switch r.Method {
	case http.MethodGet:
	case http.MethodPost:
		if readAssistantJSON(w, r, &input) != nil {
			httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
			return input, nil, decisionInvalid, false
		}
		m.mode = input.Mode
		if input.CatalogVersion != CatalogVersion {
			httpjson.Problem(w, 409, "UNSUPPORTED_CATALOG_VERSION")
			return input, nil, decisionInvalid, false
		}
		if !validSelection(input, m.audience) {
			httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
			return input, nil, decisionInvalid, false
		}
		if input.Mode == modeQuestion {
			decision, input.Question = classifyHelpQuestion(input.Question)
			if !validSelection(input, m.audience) {
				httpjson.Problem(w, 400, "INVALID_HELP_REQUEST")
				return input, nil, decisionInvalid, false
			}
			if _, ok := questionPolicy.Definitions[questionKey(input.Question)]; ok {
				decision = decisionDefinition
			}
		}
		topics = adviceTopics(input)
		if decision == decisionDeny && AdvisorEnabled() && len(input.TargetIDs) == 0 {
			if independent := independentStatusQuestion(input.Question); independent != "" {
				decision = "PARTIAL"
				topics = []adviceTopic{independent, restrictedAdvice}
			}
		}
		if AdvisorEnabled() && projection == string(statusAdvice) && (len(topics) != 1 || topics[0] != statusAdvice && topics[0] != delayAdvice) {
			httpjson.Problem(w, 400, "INVALID_HELP_PROJECTION")
			return input, nil, decisionInvalid, false
		}
	default:
		httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
		return input, nil, decisionInvalid, false
	}
	return input, topics, decision, true
}

var ErrNotVisible = errors.New("assistant object not visible")

func sourceProblem(w http.ResponseWriter, err error, missing string) {
	switch {
	case errors.Is(err, assistantauth.ErrUnauthenticated):
		w.Header().Set("WWW-Authenticate", "Bearer")
		httpjson.Problem(w, http.StatusUnauthorized, "UNAUTHORIZED")
	case errors.Is(err, assistantauth.ErrForbidden):
		httpjson.Problem(w, http.StatusForbidden, "FORBIDDEN")
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, ErrNotVisible):
		httpjson.Problem(w, http.StatusNotFound, missing)
	case errors.Is(err, ErrExpired):
		httpjson.Problem(w, http.StatusConflict, "CONTEXT_STALE")
	default:
		w.Header().Set("Retry-After", "2")
		httpjson.Problem(w, http.StatusServiceUnavailable, "HELP_SOURCE_UNAVAILABLE")
	}
}

func pickerContext(c *pb.HelpContext, scope HelpScope, v View) *pb.HelpContext {
	out := &pb.HelpContext{SchemaVersion: c.SchemaVersion, ApplicationId: c.ApplicationId, ContextId: c.ContextId, SourceRevision: c.SourceRevision, Audience: c.Audience, PolicyVersion: c.PolicyVersion, CatalogVersion: c.CatalogVersion, GeneratedAt: c.GeneratedAt, ValidUntil: c.ValidUntil, Freshness: c.Freshness}
	for _, t := range append(c.Targets, v.PickerTargets...) {
		if scope.Picker != 0 && t.Kind != scope.Picker {
			continue
		}
		switch t.Kind {
		case pb.TargetKind_TARGET_KIND_REQUIREMENT:
			if !scope.Requirements || strings.HasPrefix(t.Id, "document:") {
				continue
			}
		case pb.TargetKind_TARGET_KIND_FACTOR, pb.TargetKind_TARGET_KIND_OPTION, pb.TargetKind_TARGET_KIND_CHANGE:
			if !scope.Financial {
				continue
			}
		default:
			continue
		}
		out.Targets = append(out.Targets, &pb.Target{Id: t.Id, Kind: t.Kind, Label: t.Label})
	}
	return out
}

func localHelpDecision(req *pb.HelpRequest, decision string) *pb.HelpResponse {
	c := req.Context
	status := pb.AnswerStatus_ANSWER_STATUS_OUT_OF_SCOPE
	text := "Помощник отвечает на вопросы по текущей заявке. Для этой просьбы сведения предоставить нельзя."
	switch decision {
	case decisionClarify:
		status = pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA
		text = "Уточните, какой документ, расчёт или этап текущей заявки нужно объяснить."
	case decisionDefinition:
		status = pb.AnswerStatus_ANSWER_STATUS_ANSWERED
		text = questionPolicy.Definitions[questionKey(req.Question)]
	}
	return &pb.HelpResponse{RequestId: req.RequestId, ContextId: c.ContextId, SourceRevision: c.SourceRevision, CatalogVersion: c.CatalogVersion, GeneratedAt: timestamppb.Now(), ValidUntil: c.ValidUntil, Status: status, Source: pb.ResponseSource_RESPONSE_SOURCE_TEMPLATE, Plan: &pb.AnswerPlan{Status: status}, Blocks: []*pb.Block{{Kind: pb.BlockKind_BLOCK_KIND_DETAILS, Items: []*pb.BlockItem{{Text: text}}}}}
}

func authorizeSource(w http.ResponseWriter, r *http.Request, check func(context.Context) error) bool {
	if check == nil {
		sourceProblem(w, assistantauth.ErrUnavailable, "")
		return false
	}
	if err := check(r.Context()); err != nil {
		sourceProblem(w, err, "")
		return false
	}
	return true
}
