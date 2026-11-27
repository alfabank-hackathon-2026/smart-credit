"""Select complete fact groups for a question; never cut required facts or links."""
import re
from proto.assistant import help_pb2
from .render import question_topics
from .validation import PlanError

MAX_FACTS = 18
_STOP = {"что","как","это","мне","нет","всё","или","для","при","его","она","они","так","уже","пока"}


def question_candidates(request, candidates):
    if len(candidates) <= MAX_FACTS:
        return candidates
    statements = {s.id:s for s in request.context.statements}

    def group(root):
        pending=[root];seen=set()
        while pending:
            key=pending.pop()
            if key in seen:continue
            seen.add(key);pending.extend(statements[key].companion_ids)
        return seen

    selected=set()
    for item in candidates:
        if item.required:selected.update(group(item.id))
    if len(selected)>MAX_FACTS:
        raise PlanError("Too many composition facts")
    words={w if w.isdigit() else w[:5] for w in re.findall(r"[а-яёa-z0-9]+",request.question.casefold())
           if (len(w)>=3 or w.isdigit()) and w not in _STOP}
    topics=question_topics(request.question) or ("NEXT_STEP","DECISION","PROFILE")
    targets=set(request.target_ids)

    def order(item):
        text=" ".join(v.text for v in item.variants).casefold()
        tokens={w if w.isdigit() else w[:5] for w in re.findall(r"[а-яёa-z0-9]+",text)}
        overlap=sum(3 if w.isdigit() else 1 for w in words & tokens)
        topic=help_pb2.StatementTopic.Name(item.topic).removeprefix("STATEMENT_TOPIC_")
        return (bool(targets) and item.target_id not in targets,-overlap,topic not in topics,-item.priority,item.id)

    for item in sorted(candidates,key=order):
        linked=group(item.id)
        if len(selected|linked)<=MAX_FACTS:
            selected.update(linked)
        # Keep a focused packet; a companion chain may take it beyond this target.
        if len(selected)>=8:break
    return [s for s in request.context.statements if s.id in selected]
