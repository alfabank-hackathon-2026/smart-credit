package assistanthelp

import (
	"maps"
	"slices"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

// Only the owner-selected task projection may be used for the outbound call,
// for validating the result, and for a fallback following a provider failure.
func projectHelpRequest(original *pb.HelpRequest) *pb.HelpRequest {
	r := minimizeHelpRequest(original)
	c := r.Context
	question := r.Mode == pb.HelpMode_HELP_MODE_QUESTION
	blocked := false
	if question {
		decision, normalized := classifyHelpQuestion(r.Question)
		r.Question = normalized
		blocked = decision == decisionDeny || decision == decisionClarify || questionPolicy.Definitions[questionKey(normalized)] != ""
	}
	topics := questionTopics(r.Question)
	advisor := isAdvisorComposition(r)
	statements := map[string]*pb.Statement{}
	keep := map[string]bool{}
	targets := map[string]bool{}
	for _, id := range r.TargetIds {
		targets[id] = true
	}
	eligible := factorStatementEligibility(r)
	for _, s := range c.Statements {
		statements[s.Id] = s
		if !keepProjectedStatement(s, r, blocked, advisor, question, topics, targets, eligible) {
			continue
		}
		keep[s.Id] = true
	}
	if question && !blocked && !advisor {
		includeRelatedTopics(r, topics, keep, targets, statements, eligible)
	}
	includeProjectionCompanions(keep, statements)
	pruneHelpContext(r, keep, targets, blocked)
	return r
}

func minimizeHelpRequest(original *pb.HelpRequest) *pb.HelpRequest {
	r := proto.Clone(original).(*pb.HelpRequest)
	c := r.Context
	r.UntrustedHistory = nil
	r.UntrustedScreen = nil
	c.Documents = nil
	c.ActiveRequestIds = nil
	c.CurrentOffer = nil
	c.InputRevision = nil
	c.AssessmentId = nil
	if r.Mode != pb.HelpMode_HELP_MODE_COMPARE_OPTIONS {
		c.CalculationId = nil
	}
	if ui := c.InterfaceContext; ui != nil {
		ui.Fields = nil
		ui.Commands = slices.DeleteFunc(ui.Commands, func(cmd *pb.CommandAvailability) bool { return cmd.GetEnabled() || cmd == nil })
		for _, cmd := range ui.Commands {
			if !strings.Contains(questionKey(r.Question), questionKey(cmd.Label)) {
				cmd.Label = ""
			}
			cmd.DisabledReason = ""
		}
	}
	return r
}

func factorStatementEligibility(r *pb.HelpRequest) func(*pb.Statement) bool {
	if r.Mode != pb.HelpMode_HELP_MODE_QUESTION || len(r.TargetIds) != 0 || !assessmentFactorQuestion(r.Question) {
		return func(*pb.Statement) bool { return true }
	}
	factors := map[string]bool{}
	sources := map[string]bool{}
	for _, t := range r.Context.Targets {
		factors[t.Id] = t.Kind == pb.TargetKind_TARGET_KIND_FACTOR
	}
	for _, e := range r.Context.Evidence {
		switch e.Kind {
		case pb.EvidenceKind_EVIDENCE_KIND_FINANCIAL, pb.EvidenceKind_EVIDENCE_KIND_SCORE, pb.EvidenceKind_EVIDENCE_KIND_CHECK, pb.EvidenceKind_EVIDENCE_KIND_CALCULATION:
			sources[e.Id] = true
		}
	}
	return func(s *pb.Statement) bool {
		switch topic(s) {
		case topicScore, topicAffordability, "POLICY", topicOption:
			return factors[s.TargetId] && slices.ContainsFunc(s.EvidenceIds, func(id string) bool { return sources[id] })
		}
		return true
	}
}

func includeRelatedTopics(r *pb.HelpRequest, topics []string, keep, targets map[string]bool, statements map[string]*pb.Statement, eligible func(*pb.Statement) bool) {
	c := r.Context
	selectedTargets := map[string]bool{}
	qualityOnly := len(topics) > 0
	for _, s := range c.Statements {
		if topic(s) != topicDataQuality {
			qualityOnly = false
			if keep[s.Id] {
				selectedTargets[s.TargetId] = true
			}
		}
	}
	type subject [2]string
	sources := map[subject]bool{}
	for id := range keep {
		s := statements[id]
		if topic(s) == topicDataQuality && s.TargetId != "" && !selectedTargets[s.TargetId] && !targets[s.TargetId] && !qualityOnly && !slices.Contains(topics, topicDataQuality) {
			delete(keep, id)
			continue
		}
		sources[subject{s.TargetId, topic(s)}] = true
	}
	for _, rule := range compositionPolicy.RelatedTopics {
		if rule.Analyst && c.Audience != pb.Audience_AUDIENCE_ANALYST {
			continue
		}
		if len(rule.Terms) > 0 && !slices.ContainsFunc(rule.Terms, func(term string) bool { return strings.Contains(questionKey(r.Question), term) }) {
			continue
		}
		for _, s := range c.Statements {
			if eligible(s) && s.Required && s.TargetId != "" && sources[subject{s.TargetId, rule.Source}] && topic(s) == rule.Topic {
				keep[s.Id] = true
			}
		}
	}
}

func includeProjectionCompanions(keep map[string]bool, statements map[string]*pb.Statement) {
	var visit func(string)
	visit = func(id string) {
		for _, linked := range statements[id].CompanionIds {
			if !keep[linked] {
				keep[linked] = true
				visit(linked)
			}
		}
	}
	for id := range keep {
		visit(id)
	}
}

func controlPlan(r *pb.HelpRequest) *pb.AnswerPlan {
	p := &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_INSUFFICIENT_DATA}
	if r.Mode != pb.HelpMode_HELP_MODE_QUESTION {
		if !primary(r) {
			return p
		}
		return nil
	}
	decision, _ := classifyHelpQuestion(r.Question)
	if decision == decisionDeny {
		p.Status = pb.AnswerStatus_ANSWER_STATUS_OUT_OF_SCOPE
		return p
	}
	if decision == decisionClarify || questionPolicy.Definitions[questionKey(r.Question)] != "" || len(questionTopics(r.Question)) == 0 && len(r.TargetIds) == 0 && !isAdvisorComposition(r) {
		for _, t := range r.Context.Targets {
			if slices.Contains(r.TargetIds, t.Id) {
				p.ClarifyTargetIds = append(p.ClarifyTargetIds, t.Id)
			}
		}
		if len(p.ClarifyTargetIds) > 0 {
			p.Status = pb.AnswerStatus_ANSWER_STATUS_CLARIFY
		}
		return p
	}
	if len(r.Context.Statements) == 0 {
		return p
	}
	return nil
}

// A composer's numeric references are local to the fixed pre-dispatch packet.
// Rebuild membership from trusted input, before inspecting remote selections.
func compositionCandidates(r *pb.HelpRequest) map[string]bool {
	statements := map[string]*pb.Statement{}
	for _, s := range r.Context.Statements {
		statements[s.Id] = s
	}
	allowed := map[string]bool{}
	if r.Mode != pb.HelpMode_HELP_MODE_QUESTION {
		p := FallbackPlan(r)
		includeRequiredStatements(p, r, statements)
		for _, b := range p.Blocks {
			for _, sel := range b.Selections {
				allowed[sel.StatementId] = true
			}
		}
		return allowed
	}
	if len(statements) <= 18 {
		for id := range statements {
			allowed[id] = true
		}
		return allowed
	}
	var addGroup func(map[string]bool, string)
	addGroup = func(group map[string]bool, id string) {
		if group[id] {
			return
		}
		group[id] = true
		for _, child := range statements[id].CompanionIds {
			addGroup(group, child)
		}
	}
	for _, s := range r.Context.Statements {
		if s.Required {
			addGroup(allowed, s.Id)
		}
	}
	if len(allowed) > 18 {
		return nil
	}
	ordered := slices.Clone(r.Context.Statements)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Priority != ordered[j].Priority {
			return ordered[i].Priority > ordered[j].Priority
		}
		return ordered[i].Id < ordered[j].Id
	})
	for _, s := range ordered {
		next := maps.Clone(allowed)
		addGroup(next, s.Id)
		if len(next) <= 18 {
			allowed = next
		}
		if len(allowed) >= 8 {
			break
		}
	}
	return allowed
}

func structuredTask(r *pb.HelpRequest) bool {
	if isAdvisorComposition(r) {
		return false
	}
	switch r.Mode {
	case pb.HelpMode_HELP_MODE_COMPARE_OPTIONS, pb.HelpMode_HELP_MODE_CASE_SUMMARY:
		return true
	case pb.HelpMode_HELP_MODE_QUESTION, pb.HelpMode_HELP_MODE_ASSESSMENT, pb.HelpMode_HELP_MODE_DECISION:
	default:
		return false
	}
	if r.Mode == pb.HelpMode_HELP_MODE_QUESTION && (sourceReviewQuestion(r.Question) || len(r.TargetIds) == 0 && assessmentFactorQuestion(r.Question)) {
		return true
	}
	material, financial := 0, false
	for _, s := range r.Context.Statements {
		if topic(s) != topicDataQuality {
			material++
		}
		if topic(s) == topicAffordability || topic(s) == topicOption {
			financial = true
		}
	}
	return financial && material >= 2
}

// A selection reply must be the complete result of one possible local choice.
// This also validates order, required limitations and downstream action targets.
func matchesSelectorPlan(r *pb.HelpRequest, received *pb.AnswerPlan) bool {
	base := FallbackPlan(r)
	choices := selectorChoices(r, base)
	statements := map[string]*pb.Statement{}
	for _, s := range r.Context.Statements {
		statements[s.Id] = s
	}
	question := r.Mode == pb.HelpMode_HELP_MODE_QUESTION
	structured := structuredTask(r)
	for _, focus := range choices[:min(4, len(choices))] {
		plan := proto.Clone(base).(*pb.AnswerPlan)
		if question {
			variant := variantConcise
			if r.Detail == pb.Detail_DETAIL_DETAILED {
				variant = variantDetailed
			}
			block := &pb.PlanBlock{Kind: pb.BlockKind_BLOCK_KIND_DETAILS, Selections: []*pb.Selection{{StatementId: focus.Id, VariantId: variant}}}
			if structured {
				for _, b := range plan.Blocks {
					for _, s := range b.Selections {
						if s.StatementId != focus.Id {
							block.Selections = append(block.Selections, s)
						}
					}
				}
			}
			plan = &pb.AnswerPlan{Status: pb.AnswerStatus_ANSWER_STATUS_ANSWERED, Blocks: []*pb.PlanBlock{block}}
			for _, a := range r.Context.Actions {
				if a.TargetId == focus.TargetId && len(plan.ActionIds) < 3 {
					plan.ActionIds = append(plan.ActionIds, a.Id)
				}
			}
		} else {
			for _, b := range plan.Blocks {
				if structured && r.Mode == pb.HelpMode_HELP_MODE_CASE_SUMMARY {
					b.Selections = slices.DeleteFunc(b.Selections, func(sel *pb.Selection) bool {
						s := statements[sel.StatementId]
						return s.Id != focus.Id && !s.Required && s.Topic == pb.StatementTopic_STATEMENT_TOPIC_PROFILE
					})
				}
				sort.SliceStable(b.Selections, func(i, j int) bool {
					return b.Selections[i].StatementId == focus.Id && b.Selections[j].StatementId != focus.Id
				})
			}
		}
		plan.Blocks = slices.DeleteFunc(plan.Blocks, func(b *pb.PlanBlock) bool { return len(b.Selections) == 0 })
		includeRequiredStatements(plan, r, statements)
		if structured {
			attachStructuredActions(r, plan, statements)
		}
		if proto.Equal(plan, received) {
			return true
		}
	}
	return false
}

func assessmentFactorQuestion(question string) bool {
	key := questionKey(question)
	task := strings.Contains(key, "оценк") || strings.Contains(key, "риск")
	return task && slices.ContainsFunc(compositionPolicy.FactorTerms, func(term string) bool { return strings.Contains(key, term) })
}

func selectorChoices(r *pb.HelpRequest, base *pb.AnswerPlan) []*pb.Statement {
	available := map[string]bool{}
	for _, block := range base.Blocks {
		for _, sel := range block.Selections {
			available[sel.StatementId] = true
		}
	}
	question := r.Mode == pb.HelpMode_HELP_MODE_QUESTION
	topics := questionTopics(r.Question)
	choices := []*pb.Statement{}
	qualitySubject := question && sourceReviewQuestion(r.Question)
	for _, s := range r.Context.Statements {
		if (question || available[s.Id]) && relevant(s, r) && (topic(s) != topicDataQuality || qualitySubject) && primaryTopic(s, r) {
			choices = append(choices, s)
		}
	}
	sort.Slice(choices, func(i, j int) bool {
		a, b := choices[i], choices[j]
		aTopic, bTopic := slices.Contains(topics, topic(a)), slices.Contains(topics, topic(b))
		if aTopic != bTopic {
			return aTopic
		}
		aTarget, bTarget := slices.Contains(r.TargetIds, a.TargetId), slices.Contains(r.TargetIds, b.TargetId)
		if aTarget != bTarget {
			return aTarget
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		return a.Id < b.Id
	})
	return choices
}

func attachStructuredActions(r *pb.HelpRequest, plan *pb.AnswerPlan, statements map[string]*pb.Statement) {
	selected, targets := map[string]bool{}, map[string]bool{}
	for _, b := range plan.Blocks {
		for _, sel := range b.Selections {
			selected[sel.StatementId] = true
			targets[statements[sel.StatementId].TargetId] = true
		}
	}
	plan.ActionIds = nil
	for _, a := range r.Context.Actions {
		if targets[a.TargetId] && len(plan.ActionIds) < 3 {
			plan.ActionIds = append(plan.ActionIds, a.Id)
		}
	}
	if r.Mode == pb.HelpMode_HELP_MODE_CASE_SUMMARY && len(selected) == len(statements) {
		plan.Status = pb.AnswerStatus_ANSWER_STATUS_ANSWERED
	}
}

func keepProjectedStatement(s *pb.Statement, r *pb.HelpRequest, blocked, advisor, question bool, topics []string, targets map[string]bool, eligible func(*pb.Statement) bool) bool {
	if blocked || !eligible(s) || !relevant(s, r) || !advisor && len(r.TargetIds) > 0 && s.TargetId != "" && !targets[s.TargetId] {
		return false
	}
	if question && !advisor && len(topics) == 0 && len(r.TargetIds) == 0 {
		return false
	}
	if question && !advisor && len(topics) > 0 && !slices.Contains(topics, topic(s)) && (!s.Required || topic(s) != topicDataQuality) {
		return false
	}
	return true
}

func pruneHelpContext(r *pb.HelpRequest, keep, targets map[string]bool, blocked bool) {
	c := r.Context
	evidence := map[string]bool{}
	c.Statements = slices.DeleteFunc(c.Statements, func(s *pb.Statement) bool { return !keep[s.Id] })
	for _, s := range c.Statements {
		targets[s.TargetId] = true
		for _, id := range s.EvidenceIds {
			evidence[id] = true
		}
	}
	if r.Mode == pb.HelpMode_HELP_MODE_NEXT_STEP && c.InterfaceContext != nil && keep["s:application"] {
		for _, action := range c.Actions {
			if action.Id == actionOpenApplication {
				targets[action.TargetId] = true
			}
		}
	}
	c.Targets = slices.DeleteFunc(c.Targets, func(t *pb.Target) bool { return !targets[t.Id] })
	c.Evidence = slices.DeleteFunc(c.Evidence, func(e *pb.Evidence) bool { return !evidence[e.Id] })
	c.Actions = slices.DeleteFunc(c.Actions, func(a *pb.Action) bool { return blocked || !targets[a.TargetId] })
}
