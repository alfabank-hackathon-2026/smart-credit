package assistanthelp

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
)

var (
	commandClauses        = regexp.MustCompile(`[.!?;,\n]|(?:^|\s)(?:но|однако)(?:\s|$)`)
	commandNegativeBefore = regexp.MustCompile(`(?:^|\s)(?:не|нельзя|невозможно|недоступно)(?:\s+(?:сейчас|пока|ещ[её])){0,2}$`)
	commandNegativeAfter  = regexp.MustCompile(`^(?:(?:сейчас|пока|ещ[её])\s+){0,2}(?:нельзя|недоступн[а-яё]*|невозможно|не\s+(?:получится|можно))`)
	commandQuotes         = regexp.MustCompile(`[«»"'“”]`)

	compositionClicks           = regexp.MustCompile(`(?i)нажм[а-яё]*`)
	compositionClickPrefix      = regexp.MustCompile(`(?i)нажм[а-яё]*\s+(?:на\s+)?(?:кнопк[а-яё]*\s+)?`)
	compositionDisabledCommands = func() map[string]*regexp.Regexp {
		out := map[string]*regexp.Regexp{}
		for id, pattern := range compositionPolicy.DisabledCommands {
			out[id] = regexp.MustCompile("(?i)" + pattern)
		}
		return out
	}()
)

func commandSupport(text string, actions []*pb.Action, screen *pb.InterfaceContext) (string, error) {
	labels := []string{}
	for _, a := range actions {
		labels = append(labels, a.Label)
	}
	for _, command := range screen.GetCommands() {
		if !command.Enabled {
			if pattern := compositionDisabledCommands[command.Id]; pattern != nil {
				for _, clause := range commandClauses.Split(commandQuotes.ReplaceAllString(strings.ToLower(text), ""), -1) {
					for _, match := range pattern.FindAllStringIndex(clause, -1) {
						before, after := strings.TrimSpace(clause[:match[0]]), strings.TrimSpace(clause[match[1]:])
						if !commandNegativeBefore.MatchString(before) && !commandNegativeAfter.MatchString(after) {
							return "", errors.New("UNAVAILABLE_COMMAND")
						}
					}
				}
			}
		} else {
			labels = append(labels, command.Label)
		}
	}
	allowed := map[string]bool{}
	source := []string{}
	for _, label := range labels {
		allowed[strings.ToLower(strings.TrimSpace(label))] = true
		source = append(source, "Нажмите кнопку «"+label+"».")
	}
	prefixes := compositionClickPrefix.FindAllStringIndex(text, -1)
	if len(prefixes) != len(compositionClicks.FindAllString(text, -1)) {
		return "", errors.New("UNKNOWN_COMPOSITION_BUTTON")
	}
	for _, match := range prefixes {
		if !knownCompositionButton(text[match[1]:], allowed) {
			return "", errors.New("UNKNOWN_COMPOSITION_BUTTON")
		}
	}
	return strings.Join(source, " "), nil
}

func knownCompositionButton(suffix string, labels map[string]bool) bool {
	suffix = strings.ToLower(strings.TrimSpace(suffix))
	first, size := utf8.DecodeRuneInString(suffix)
	quoted := strings.ContainsRune("«\"'“", first)
	if quoted {
		suffix = suffix[size:]
	}
	for label := range labels {
		if !strings.HasPrefix(suffix, label) {
			continue
		}
		after := suffix[len(label):]
		next, _ := utf8.DecodeRuneInString(after)
		if quoted && after != "" && strings.ContainsRune("»\"'”", next) {
			return true
		}
		if !quoted && (after == "" || !unicode.IsLetter(next) && !unicode.IsDigit(next)) {
			return true
		}
	}
	return false
}
