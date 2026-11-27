"""Check quoted buttons against server actions; browser observations cannot grant access."""
import re
from .validation import PlanError

_CLICK = re.compile(r"нажм[а-яё]*", re.IGNORECASE)
_CLICK_PREFIX = re.compile(r"нажм[а-яё]*\s+(?:на\s+)?(?:кнопк[а-яё]*\s+)?",re.IGNORECASE)


def known_button(suffix,labels):
    suffix=suffix.strip().casefold()
    quoted=bool(suffix and suffix[0] in '«"\'“')
    if quoted:suffix=suffix[1:]
    for label in labels:
        if not suffix.startswith(label):continue
        after=suffix[len(label):]
        if quoted and after and after[0] in '»"\'”':return True
        if not quoted and (not after or not after[0].isalnum()):return True
    return False


def negated_command(clause, match):
    before=clause[:match.start()].rstrip();after=clause[match.end():].lstrip()
    prefix=r"(?:^|\s)(?:не|нельзя|невозможно|недоступно)(?:\s+(?:сейчас|пока|ещ[её])){0,2}$"
    suffix=r"^(?:(?:сейчас|пока|ещ[её])\s+){0,2}(?:нельзя|недоступн[а-яё]*|невозможно|не\s+(?:получится|можно))"
    return re.search(prefix,before) or re.search(suffix,after)


def command_support(text, actions, interface, disabled_patterns):
    if not isinstance(text,str):
        raise PlanError("Invalid generated text")
    for command in interface.commands:
        pattern = disabled_patterns.get(command.id)
        if not command.enabled and pattern:
            unquoted=re.sub(r"[«»\"'“”]","",text.casefold())
            for clause in re.split(r"[.!?;,\n]|\bно\b|\bоднако\b",unquoted):
                for match in re.finditer(pattern,clause,re.IGNORECASE):
                    if not negated_command(clause,match):raise PlanError("Unavailable command")
    labels = [action.label for action in actions] + [command.label for command in interface.commands if command.enabled]
    allowed = {label.strip().casefold() for label in labels}
    clicks = list(_CLICK.finditer(text))
    prefixes=list(_CLICK_PREFIX.finditer(text))
    if len(clicks)!=len(prefixes) or any(not known_button(text[match.end():],allowed) for match in prefixes):
        raise PlanError("Unknown button")
    return " ".join("Нажмите кнопку «" + label + "»." for label in labels)
