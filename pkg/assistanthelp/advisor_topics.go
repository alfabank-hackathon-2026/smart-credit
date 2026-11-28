package assistanthelp

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AdvisorEnabled gates both the read projection and public explanations so that a
// rolling rollback still accepts requests from an already deployed web client.
func AdvisorEnabled() bool {
	value, ok := os.LookupEnv("ASSISTANT_ADVISOR_ENABLED")
	if !ok || value == "" {
		return true
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

type adviceTopic string

const (
	reviewAdvice        adviceTopic = "current-review"
	statusAdvice        adviceTopic = "status"
	delayAdvice         adviceTopic = "delay"
	documentsAdvice     adviceTopic = "missing-documents"
	coverageAdvice      adviceTopic = "coverage"
	ruleAdvice          adviceTopic = "rule"
	statementRuleAdvice adviceTopic = "statement-rule"
	workflowAdvice      adviceTopic = "workflow"
	fileAdvice          adviceTopic = "file"
	restrictedAdvice    adviceTopic = "restricted"
	unrecognizedAdvice  adviceTopic = "unrecognized"
)

var (
	reviewQuestion = regexp.MustCompile(`^(?:(?:почему|как долго|долго ли) (?:банк )?(?:сейчас |все еще |еще )?рассматривает (?:мою |эту )?заявку|(?:как|на каком этапе) (?:сейчас )?(?:идет|проходит|находится) (?:рассмотрение|обработка) (?:моей |этой )?заявки|(?:что известно|какие есть сведения) о (?:текущем |ходе )?рассмотрении (?:этого |моего )?(?:дела|заявки))$`)
	clauseBreak    = regexp.MustCompile(`[?!.;,]+|\s+а также\s+|\s+и\s+|\s+а\s+`)
	cleanAdvice    = strings.NewReplacer("ё", "е", "?", "", "!", "", ".", "", ",", "")
)

func trimAdvicePoliteness(q string) string {
	words := strings.Fields(q)
	for len(words) > 0 && (words[0] == "подскажи" || words[0] == "подскажите" || words[0] == "пожалуйста") {
		words = words[1:]
	}
	if len(words) > 0 && words[len(words)-1] == "пожалуйста" {
		words = words[:len(words)-1]
	}
	return strings.Join(words, " ")
}

func topicForClause(q string) adviceTopic {
	if reviewQuestion.MatchString(q) {
		return reviewAdvice
	}
	switch q {
	case "пока банк рассматривает заявку что от меня требуется", "почему банк сейчас рассматривает мою заявку", "что известно о текущем рассмотрении этого дела", "что известно о текущем рассмотрении заявки", "почему моя заявка сейчас на рассмотрении":
		return reviewAdvice
	case "какой статус", "какой текущий статус", "какой статус заявки", "какой текущий статус заявки", "какой у заявки статус", "какой сейчас статус заявки", "статус заявки", "статус", "на каком этапе заявка", "на каком этапе моя заявка", "где сейчас заявка", "что со статусом заявки":
		return statusAdvice
	case "почему статус не меняется", "почему не меняется статус", "почему заявка не движется", "почему заявка стоит", "почему так долго", "почему статус заявки не меняется", "почему заявка зависла", "почему заявка застряла", "почему застряла заявка", "почему зависла заявка", "почему моя заявка застряла", "почему моя заявка зависла", "почему заявка еще на рассмотрении":
		return delayAdvice
	case "каких документов не хватает", "каких документов не хватает по заявке", "каких документов еще не хватает", "какие документы нужны", "какие документы нужны по заявке", "какие документы нужны для заявки", "какие документы еще нужны", "какие документы добавить", "что из документов нужно приложить", "какие документы нужно приложить", "чего не хватает из документов", "покажи список недостающих документов", "список недостающих документов":
		return documentsAdvice
	case "посчитай покрытие", "рассчитай покрытие", "покрытие закупки", "рассчитай покрытие закупки", "посчитай покрытие закупки", "хватит ли денег на закупку", "хватит ли предложения на закупку", "хватит ли кредита на закупку", "покроет ли предложение закупку", "покрывает ли предложение закупку", "сколько не хватает на закупку":
		return coverageAdvice
	case "объясни правило", "объясни правило банка", "какое правило применяется", "зачем эти документы", "почему нужен этот документ":
		return ruleAdvice
	case "зачем нужна выписка", "зачем вам выписка", "зачем банку выписка", "почему нужна выписка", "почему нужна банковская выписка", "зачем нужна банковская выписка", "за какой период нужна выписка", "что значит cash_flow", "объясни правило по выписке":
		return statementRuleAdvice
	case "проверь выписку", "проверь документ", "проверь документы", "проверь файл", "сравни выписки", "сравни две выписки":
		return fileAdvice
	default:
		if isWorkflowQuestion(q) {
			return workflowAdvice
		}
		return unrecognizedAdvice
	}
}

// Match complete clauses only. Extra conditions, amounts and periods typed in chat
// may change a question's meaning and must not be dropped by a substring match.
func adviceTopics(in SelectionRequest) []adviceTopic {
	if !AdvisorEnabled() {
		return nil
	}
	if in.Mode == modeRequirement && len(in.TargetIDs) == 1 {
		return []adviceTopic{ruleAdvice}
	}
	if in.Mode != modeQuestion {
		return nil
	}
	var topics []adviceTopic
	statementMentioned := false
	text := strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(in.Question, "ё", "е"))), " ")
	if q := strings.TrimSpace(cleanAdvice.Replace(text)); len(in.TargetIDs) == 0 && topicForClause(q) == reviewAdvice {
		return []adviceTopic{delayAdvice, workflowAdvice}
	}
	for _, part := range clauseBreak.Split(text, -1) {
		q := strings.TrimSpace(cleanAdvice.Replace(part))
		q = trimAdvicePoliteness(strings.TrimPrefix(q, "а "))
		if q == "" {
			continue
		}
		t := topicForClause(q)
		if t == reviewAdvice {
			for _, item := range []adviceTopic{delayAdvice, workflowAdvice} {
				if !slices.Contains(topics, item) {
					topics = append(topics, item)
				}
			}
			continue
		}
		if t == fileAdvice && strings.Contains(q, "выписк") {
			statementMentioned = true
		}
		if !slices.Contains(topics, t) {
			topics = append(topics, t)
		}
	}
	if idx := slices.Index(topics, ruleAdvice); idx >= 0 && statementMentioned && !slices.Contains(topics, statementRuleAdvice) {
		topics[idx] = statementRuleAdvice
	}
	if len(in.TargetIDs) > 0 {
		// A clarification button replays the original question with its selected requirement.
		if len(in.TargetIDs) == 1 && strings.HasPrefix(in.TargetIDs[0], "requirement:") {
			for _, t := range topics {
				if t == ruleAdvice || t == statementRuleAdvice {
					return []adviceTopic{t}
				}
			}
		}
		return nil
	}
	if len(topics) == 1 && (topics[0] == unrecognizedAdvice || topics[0] == workflowAdvice) {
		return nil
	}
	return topics
}

// Two complete, independent sentences may ask for status and an unavailable
// disclosure. A condition, reference or quoted passage keeps the request whole.
func independentStatusQuestion(q string) adviceTopic {
	key := questionKey(q)
	for _, s := range []string{"«", "»", "\"", "если", "только", "при условии", "кроме", "тогда", "иначе", "после этого"} {
		if strings.Contains(key, s) {
			return ""
		}
	}
	parts := strings.FieldsFunc(key, func(r rune) bool { return r == '?' || r == ';' })
	if len(parts) != 2 {
		return ""
	}
	var allowed adviceTopic
	denied := false
	for _, part := range parts {
		t := topicForClause(trimAdvicePoliteness(strings.TrimSpace(part)))
		if t == statusAdvice || t == delayAdvice {
			allowed = t
			continue
		}
		decision, _ := classifyHelpQuestion(part)
		if decision != decisionDeny {
			return ""
		}
		denied = true
	}
	if !denied {
		return ""
	}
	return allowed
}
