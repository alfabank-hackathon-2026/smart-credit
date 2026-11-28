package assistanthelp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

func articleTopic(topic adviceTopic) bool {
	return topic == knowledgeLookup || strings.HasPrefix(string(topic), "knowledge-")
}

// An article lookup selects one source per independent question. Keep each
// verified paraphrase instead of replacing it with the complete publication.
func answerAdvisorQuestion(ctx context.Context, target string, req *pb.HelpRequest, v View, topics []adviceTopic, parsed []intentPart) (*pb.HelpResponse, error) {
	var questions, others []string
	if req.Mode == pb.HelpMode_HELP_MODE_QUESTION && len(req.TargetIds) == 0 && slices.ContainsFunc(topics, articleTopic) {
		// The semantic parser may have grouped a paraphrased offer field in a
		// different span from the lexical advisor. Do not search for that
		// field in an article or drop a neighbouring general question.
		var clauses []string
		if len(parsed) == 0 {
			clauses = adviceClauses(strings.ReplaceAll(questionKey(req.Question), "ё", "е"))
		} else {
			for _, part := range parsed {
				if len(part.topics) > 0 {
					others = append(others, part.question)
					continue
				}
				clauses = append(clauses, adviceClauses(strings.ReplaceAll(questionKey(part.question), "ё", "е"))...)
			}
		}
		var previous adviceTopic
		for _, clause := range clauses {
			q := trimAdvicePoliteness(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(clause), "а ")))
			if q == "" {
				continue
			}
			previous = topicForFollowingClause(q, previous)
			if articleTopic(previous) {
				if !slices.Contains(questions, q) {
					questions = append(questions, q)
				}
			} else {
				others = append(others, q)
			}
		}
	}
	if len(questions) == 0 {
		return caseAdvice(ctx, target, req, v, topics)
	}
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout())
	defer cancel()
	// Keep the original binding for the case access recheck in ServeHTTP.
	original := proto.Clone(req).(*pb.HelpRequest)
	var answer *pb.HelpResponse
	caseTopics := slices.DeleteFunc(slices.Clone(topics), articleTopic)
	if len(caseTopics) > 0 {
		part := proto.Clone(original).(*pb.HelpRequest)
		part.Question = strings.Join(others, "? ")
		var err error
		answer, err = caseAdvice(ctx, target, part, v, caseTopics)
		if err != nil {
			return nil, err
		}
	}
	for i, q := range questions {
		part := minimizeHelpRequest(original)
		part.Question = q
		found, err := lookupKnowledge(ctx, target, part, v, time.Now().UTC())
		if err != nil {
			found = localHelpDecision(part, decisionClarify, []adviceTopic{knowledgeLookup})
			found.FallbackReason = pb.FallbackReason_FALLBACK_REASON_MODEL_UNAVAILABLE
		}
		if found.Status != pb.AnswerStatus_ANSWER_STATUS_ANSWERED && len(questions)+len(caseTopics) > 1 &&
			found.Blocks[0].Items[0].Text == clarificationReply(knowledgeLookup) {
			if !sourceNarration.MatchString(q) {
				found.Blocks[0].Items[0].Text = "По вопросу «" + q + "» пока нет подтверждённого ответа."
			} else {
				found.Blocks[0].Items[0].Text = fmt.Sprintf("Для вопроса %d пока нет подтверждённого ответа.", i+1)
			}
		}
		answer = joinAdvisorAnswers(answer, found)
	}
	if answer.ValidUntil.AsTime().Before(req.Context.ValidUntil.AsTime()) {
		req.Context.ValidUntil = answer.ValidUntil
	}
	return answer, nil
}

var errAdvisorSelection = errors.New("invalid advisor selection")

// These fields describe the bank's offer or recorded events. Keep the owner's
// exact wording even when an adjacent question needs a model explanation.
func fixedAdviceTopic(t adviceTopic) bool {
	return slices.Contains(compositionPolicy.FixedAdvisorFields, t)
}

func caseAdvice(ctx context.Context, target string, req *pb.HelpRequest, v View, topics []adviceTopic) (*pb.HelpResponse, error) {
	answer, err := advisorAnswer(req, v, topics, time.Now().UTC())
	if err != nil {
		return nil, errAdvisorSelection
	}
	if len(topics) > 0 && !slices.ContainsFunc(topics, func(t adviceTopic) bool {
		return !fixedAdviceTopic(t)
	}) {
		return answer, nil
	}
	if target != "" && req.Mode == pb.HelpMode_HELP_MODE_QUESTION {
		switch answer.Status {
		case pb.AnswerStatus_ANSWER_STATUS_ANSWERED:
			answer = composeAdvisor(ctx, target, req, answer)
		case pb.AnswerStatus_ANSWER_STATUS_PARTIAL:
			// Data availability is set by the owner. A verified explanation of
			// missing facts must not upgrade the overall answer to complete.
			packet := minimizeHelpRequest(req)
			packet.Context.InterfaceContext = nil
			for _, fact := range packet.Context.Statements {
				fact.Required = true
			}
			if isAdvisorComposition(packet) {
				base := proto.Clone(answer).(*pb.HelpResponse)
				base.Status = pb.AnswerStatus_ANSWER_STATUS_ANSWERED
				base.Plan.Status = base.Status
				phrased := composeAdvisor(ctx, target, req, base)
				phrased.Status = answer.Status
				phrased.Plan.Status = answer.Status
				answer = phrased
			}
		}
	}
	// Some plan-specific document questions become article-only once the
	// owner establishes that there is no matching requirement in the case.
	if len(req.Context.Statements) == 1 && strings.HasPrefix(req.Context.Statements[0].Id, "s:advice:knowledge-") &&
		answer.PromptVersion != compositionPolicy.KnowledgeVersion {
		return localHelpDecision(req, decisionClarify, []adviceTopic{knowledgeLookup}), nil
	}
	return answer, nil
}

// Only joins independently validated replies for the same snapshot; no
// application data from a different request participates in this response.
func joinAdvisorAnswers(out, part *pb.HelpResponse) *pb.HelpResponse {
	if out == nil {
		return part
	}
	out.Blocks = append(out.Blocks, part.Blocks...)
	out.Plan.Blocks = append(out.Plan.Blocks, part.Plan.Blocks...)
	for _, e := range part.Evidence {
		if !slices.ContainsFunc(out.Evidence, func(used *pb.Evidence) bool { return e.Id == used.Id }) {
			out.Evidence = append(out.Evidence, e)
		}
	}
	// Article responses carry no navigation actions or selectable targets.
	if out.Status != part.Status {
		out.Status = pb.AnswerStatus_ANSWER_STATUS_PARTIAL
		out.Plan.Status = out.Status
	}
	if part.ValidUntil.AsTime().Before(out.ValidUntil.AsTime()) {
		out.ValidUntil = part.ValidUntil
	}
	if out.Source != pb.ResponseSource_RESPONSE_SOURCE_MODEL && part.Source == pb.ResponseSource_RESPONSE_SOURCE_MODEL {
		out.Source, out.PromptVersion, out.ModelVersion = part.Source, part.PromptVersion, part.ModelVersion
	}
	if part.FallbackReason != pb.FallbackReason_FALLBACK_REASON_NONE {
		out.FallbackReason = part.FallbackReason
	}
	return out
}
