package assistanthelp

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

//go:embed question-policy.json
var questionPolicyBytes []byte

const (
	rateStem           = "ставк"
	decisionDeny       = "DENY"
	decisionClarify    = "CLARIFY"
	decisionDefinition = "DEFINITION"
	decisionOutside    = "OUTSIDE"
	decisionAccept     = "ACCEPT"
	decisionInvalid    = "INVALID"
	targetAssessment   = "assessment"
	factorProjection   = "FACTORS"
)

type questionRules struct {
	AdvisorStatements      []string `json:"advisor_statements"`
	Version                string
	Normalize, Definitions map[string]string
	Deny, Clarify          []string
	Topics                 map[string][]string
}

var (
	questionPolicy     = loadQuestionRules()
	denyExpressions    = compileQuestionRules(questionPolicy.Deny)
	clarifyExpressions = compileQuestionRules(questionPolicy.Clarify)
)

func loadQuestionRules() questionRules {
	var rules questionRules
	if err := json.Unmarshal(questionPolicyBytes, &rules); err != nil {
		panic(err)
	}
	return rules
}

func compileQuestionRules(patterns []string) []*regexp.Regexp {
	expressions := make([]*regexp.Regexp, 0, len(patterns))
	for _, pattern := range patterns {
		expressions = append(expressions, regexp.MustCompile(pattern))
	}
	return expressions
}

func questionKey(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func classifyHelpQuestion(question string) (decision, normalized string) {
	normalized = strings.TrimSpace(question)
	key := questionKey(normalized)
	if replacement, ok := questionPolicy.Normalize[key]; ok {
		normalized = replacement
		key = questionKey(normalized)
	}
	for _, r := range denyExpressions {
		if r.MatchString(key) {
			return decisionDeny, normalized
		}
	}
	for _, r := range clarifyExpressions {
		if r.MatchString(key) {
			return decisionClarify, normalized
		}
	}
	if normalized != question {
		return "NORMALIZE", normalized
	}
	return decisionAccept, normalized
}

func isLocalHelpDecision(decision string) bool {
	return decision == decisionDeny || decision == decisionClarify || decision == decisionDefinition || decision == decisionOutside
}

// HelpScope is the data owner's read plan. A metadata-only read needs no
// financial calculation, document archive or personal profile.
type HelpScope struct {
	List, SourceReview                                                   bool
	FinancialTask                                                        string
	Events, Financial, Requirements, Workflow, Decision, Coverage, Offer bool
	Picker                                                               pb.TargetKind
	TargetIDs, QuoteFields                                               []string
}

func isFinancialSourceReview(in SelectionRequest, audience pb.Audience, decision string, topics []adviceTopic) bool {
	if audience != pb.Audience_AUDIENCE_ANALYST || decision != decisionAccept || in.Mode != modeQuestion || len(in.TargetIDs) != 0 {
		return false
	}
	key := questionKey(in.Question)
	return sourceMentions(key) >= 2 && sourceReviewQuestion(key) && !slices.ContainsFunc(topics, func(t adviceTopic) bool {
		// Independent questions about an authorized quote retain the financial
		// source review. Other advisor topics still take their scoped route.
		switch t {
		case unrecognizedAdvice, workflowAdvice, offerRateAdvice, offerTermAdvice, offerAmountAdvice, offerPaymentAdvice:
			return false
		default:
			return true
		}
	})
}

// A separate question about financing retains its own evidence source.
func financialSourceScope(in SelectionRequest) HelpScope {
	scope := HelpScope{SourceReview: true, Workflow: true}
	for _, sentence := range sourceReviewSentences.Split(questionKey(in.Question), -1) {
		review := sourceReviewSentence(sentence)
		for _, clause := range questionClauses.Split(sentence, -1) {
			if review && (sourceMentions(clause) > 0 || sourceReviewSentence(clause)) {
				continue
			}
			if !mentionsTerm(clause, questionPolicy.Topics["finance"]) {
				continue
			}
			clause = strings.ReplaceAll(clause, "ё", "е")
			matched := false
			for _, field := range []struct{ name, stem string }{{"rate", rateStem}, {"term", "срок"}, {"monthly_payment", "платеж"}, {"amount", "сумм"}} {
				if strings.Contains(clause, field.stem) {
					matched = true
					if slices.Contains(scope.QuoteFields, field.name) {
						continue
					}
					scope.QuoteFields = append(scope.QuoteFields, field.name)
				}
			}
			if !matched {
				scope.selectQuestion(SelectionRequest{Mode: modeQuestion, Question: clause}, "")
			}
		}
	}
	return scope
}

func helpScope(in SelectionRequest, topics []adviceTopic, projection, method, decision string) HelpScope {
	scope := HelpScope{FinancialTask: in.Mode}
	if method == "GET" {
		return pickerScope(projection)
	}
	if isLocalHelpDecision(decision) {
		return scope
	}
	scope.TargetIDs = in.TargetIDs
	for _, topic := range topics {
		switch topic {
		case delayAdvice:
			scope.Events = true
		case documentsAdvice, ruleAdvice, statementRuleAdvice, statementPeriodAdvice, statementReceiptAdvice, statementReviewAdvice:
			scope.Requirements = true
		case offerAmountAdvice, offerTermAdvice, offerRateAdvice, offerExpiryAdvice, earlyRepaymentFeeAdvice, offerPaymentAdvice:
			scope.Offer = true
		case coverageAdvice:
			scope.Coverage = true
		case workflowAdvice:
			scope.Workflow = true
		}
	}
	if len(topics) > 0 {
		return scope
	}
	switch in.Mode {
	case modeAssessment, modeCaseSummary, modeCompareOptions, modeChanges:
		scope.Financial = true
	case decisionCode:
		scope.Decision = true
	case topicNextStep:
		scope.Workflow = true
	case modeRequirement:
		scope.Requirements = true
	case modeQuestion:
		scope.selectQuestion(in, projection)
	}
	return scope
}

func (scope *HelpScope) selectQuestion(in SelectionRequest, projection string) {
	if projection == string(statusAdvice) {
		return
	}
	if len(in.TargetIDs) == 0 && assessmentFactorQuestion(in.Question) {
		scope.FinancialTask = factorProjection
		scope.Financial = true
		return
	}
	if isWorkflowSelection(in.Mode, in.Question, in.TargetIDs) {
		scope.Workflow = true
		return
	}

	key := questionKey(in.Question)
	for name, terms := range questionPolicy.Topics {
		if !slices.ContainsFunc(terms, func(term string) bool { return strings.Contains(key, term) }) {
			continue
		}
		switch name {
		case "finance":
			scope.Financial = true
			scope.Coverage = strings.Contains(key, "покры") || strings.Contains(key, "закуп") || strings.Contains(key, "оферт") || strings.Contains(key, "предложен")
		case "decision":
			scope.Decision = true
		case string(statusAdvice):
			scope.Events = true
		case targetRequirements:
			scope.Requirements = true
		case "workflow":
			scope.Workflow = true
		}
	}
	for _, id := range in.TargetIDs {
		if strings.HasPrefix(id, "requirement:") || strings.HasPrefix(id, "document:") {
			scope.Requirements = true
		}
	}
}

func pickerScope(projection string) HelpScope {
	scope := HelpScope{List: true, FinancialTask: projection}
	switch projection {
	case string(statusAdvice):
		scope.Events = true
	case targetRequirements:
		scope.Requirements = true
		scope.Picker = pb.TargetKind_TARGET_KIND_REQUIREMENT
	case "options":
		scope.Financial = true
		scope.Picker = pb.TargetKind_TARGET_KIND_OPTION
	case targetAssessment:
		scope.Financial = true
		scope.Picker = pb.TargetKind_TARGET_KIND_FACTOR
	case "changes":
		scope.Financial = true
		scope.Picker = pb.TargetKind_TARGET_KIND_CHANGE
	case "":
		scope.Financial = true
		scope.Requirements = true // compatibility with v1 target pickers
	}
	return scope
}

// FinancialSQL accepts the owner's result in src.result and a server-supplied
// analyst permission in src.include_internal. $3
// binds FinancialTask and $4 binds the permitted selection requested by the user.
const FinancialSQL = `CASE WHEN src.result IS NULL THEN NULL
 WHEN $3::text='FACTORS' THEN jsonb_build_object(
 'assessment_id',src.result->'assessment_id','valid_until',src.result->'valid_until',
 'financial',CASE WHEN jsonb_typeof(src.result->'financial')='object' THEN jsonb_build_object(
   'period_from',src.result#>'{financial,period_from}','period_to',src.result#>'{financial,period_to}') END,
 'risk',CASE WHEN src.include_internal THEN jsonb_build_object('factors',(SELECT jsonb_agg(jsonb_build_object(
   'factor_id',f->'factor_id','value',f->'value','unit',f->'unit','contribution',f->'contribution','max_points',f->'max_points',
   'period_from',f->'period_from','period_to',f->'period_to') ORDER BY n)
 FROM jsonb_array_elements(NULLIF(src.result#>'{risk,factors}','null'::jsonb)) WITH ORDINALITY AS factors(f,n))) END,
 'checks',CASE WHEN src.include_internal THEN jsonb_build_object('sources',(SELECT jsonb_agg(jsonb_build_object(
   'kind',x->'kind','role',x->'role','match',x->'match','status',x->'status','conclusion',x->'conclusion',
   'provenance',jsonb_build_object('is_mock',x#>'{provenance,is_mock}','source_ref',x#>'{provenance,source_ref}','observed_at',x#>'{provenance,observed_at}')) ORDER BY n)
 FROM jsonb_array_elements(NULLIF(src.result#>'{checks,sources}','null'::jsonb)) WITH ORDINALITY AS checks(x,n) WHERE n<=20)) END)
 WHEN $3='COMPARE_OPTIONS' THEN jsonb_build_object(
 'assessment_id',src.result->'assessment_id','valid_until',src.result->'valid_until',
 'candidates',(SELECT jsonb_agg(item ORDER BY n)
 FROM jsonb_array_elements(NULLIF(src.result->'candidates','null'::jsonb)) WITH ORDINALITY AS options(item,n)
 WHERE item->>'candidate_id'=ANY($4::text[])))
 WHEN $3='CHANGES' THEN jsonb_build_object('assessment_id',src.result->'assessment_id','valid_until',src.result->'valid_until',
 'changes',(SELECT jsonb_agg(CASE WHEN ('change:' || (n-1)::text)=ANY($4::text[]) THEN item ELSE jsonb_build_object('path',item->'path') END ORDER BY n)
 FROM jsonb_array_elements(NULLIF(src.result->'changes','null'::jsonb)) WITH ORDINALITY AS changes(item,n) WHERE n<=10))
 WHEN $3 IN ('ASSESSMENT','QUESTION') AND cardinality($4::text[])>0 THEN jsonb_build_object(
 'assessment_id',src.result->'assessment_id','valid_until',src.result->'valid_until',
 'financial',CASE WHEN 'cashflow'=ANY($4) THEN src.result->'financial' END,
 'original_failure_codes',CASE WHEN 'original-failures'=ANY($4) THEN src.result->'original_failure_codes' END,
 'risk',jsonb_build_object('factors',(SELECT jsonb_agg(f ORDER BY n) FROM jsonb_array_elements(NULLIF(src.result->'risk'->'factors','null'::jsonb)) WITH ORDINALITY AS fs(f,n) WHERE f->>'factor_id'=ANY($4))),
 'checks',CASE WHEN EXISTS(SELECT 1 FROM unnest($4::text[]) target WHERE target LIKE 'source:%') THEN src.result->'checks' END,
 'candidates',(SELECT jsonb_agg(item ORDER BY n) FROM jsonb_array_elements(NULLIF(src.result->'candidates','null'::jsonb)) WITH ORDINALITY AS options(item,n)
 WHERE item->>'candidate_id'=ANY($4) OR ('amount_gap'=ANY($4) AND (item->>'uncovered_need_kopecks')::bigint>0)))
 ELSE src.result END`

func (s HelpScope) NeedsPurchase() bool {
	return !s.List && (s.Coverage || s.Financial && s.FinancialTask != modeChanges && s.FinancialTask != factorProjection)
}

func (s HelpScope) NeedsOffer() bool {
	return !s.List && (s.Offer || s.Workflow || s.Decision || s.Coverage || s.FinancialTask == modeCaseSummary || slices.Contains(s.TargetIDs, "current-offer"))
}

func validSelection(in SelectionRequest, audience pb.Audience) bool {
	if !validContextID(in.ContextID) || in.SourceRevision == "" || len(in.SourceRevision) > 160 || (in.Detail != "CONCISE" && in.Detail != "DETAILED") {
		return false
	}
	m := pb.HelpMode_value["HELP_MODE_"+in.Mode]
	if m < 1 || m > 8 || in.Mode == modeCaseSummary && audience != pb.Audience_AUDIENCE_ANALYST {
		return false
	}
	n := len(in.TargetIDs)
	if n > 3 || (in.Mode == modeRequirement || in.Mode == modeChanges) && n != 1 || in.Mode == modeCompareOptions && n < 2 || in.Mode == modeAssessment && n > 1 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range in.TargetIDs {
		if id == "" || len(id) > 160 || seen[id] || strings.IndexFunc(id, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
			return false
		}
		seen[id] = true
	}
	if in.Mode == modeQuestion {
		if strings.TrimSpace(in.Question) == "" || utf8.RuneCountInString(in.Question) > 1000 {
			return false
		}
	} else if in.Question != "" {
		return false
	}
	fields := []*pb.ScreenField{}
	if audience == pb.Audience_AUDIENCE_CLIENT {
		for _, id := range []string{"amount", "term", "purpose", "description"} {
			fields = append(fields, &pb.ScreenField{Id: id})
		}
	}
	return validateUntrustedContext(&pb.HelpRequest{Context: &pb.HelpContext{Audience: audience, SourceRevision: in.SourceRevision, InterfaceContext: &pb.InterfaceContext{Fields: fields}}, UntrustedScreen: in.UntrustedScreen, UntrustedHistory: in.UntrustedHistory}) == nil
}
