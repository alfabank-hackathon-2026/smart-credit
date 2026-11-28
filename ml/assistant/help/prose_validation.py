"""Targeted checks for numeric bindings and known unsupported claims.

These checks do not prove semantic entailment of arbitrary natural language.
"""
import re
import unicodedata
from decimal import Decimal
from datetime import date
from proto.assistant import help_pb2
from .validation import PlanError
from .composition_actions import negated_command
from .prompts import POLICY

QUANTITY = re.compile(r"([+−-]?[0-9]+(?:[ \u00a0\u202f][0-9]{3})*(?:[.,][0-9]+)?)\s*(млн|миллион[а-яё]*|тыс\.?|тысяч[а-яё]*)?\s*(руб(?:\.|[а-яё]*)?|₽|%|процент[а-яё]*|мес(?:\.|[а-яё]*)?|лет|год[а-яё]*|дней|дня|день|минут[а-яё]*|час[а-яё]*)?",re.I)
DATES = re.compile(r"\b(?:[0-9]{4}-[0-9]{2}-[0-9]{2}|[0-9]{2}\.[0-9]{2}\.[0-9]{4})\b")
PROTOCOL = re.compile(r"\b(?:ANSWERED|CLARIFY|INSUFFICIENT_DATA|OUT_OF_SCOPE|NEXT_STEP|HELP_MODE_[A-Z_]+|STATEMENT_TOPIC_[A-Z_]+|RESPONSE_SOURCE_[A-Z_]+)\b|\[\s*[0-9]+(?:\s*,\s*[0-9]+)*\s*\]")
SELF_ACTION = re.compile(r"(?:^|[^а-яёa-z])(?:я|мы|ассистент|помощник)\s+(?:уже\s+)?(?:отправил[аи]?|подписал[аи]?|утвердил[аи]?|одобрил[аи]?|создал[аи]?|принял[аи]?|отправлю|подпишу|утвержу|одобрю|создам|приму)[^.!?\n]{0,32}(?:заявк|оферт|предложени|решени|документ|согласи|запрос)",re.I)
NAMED_PRODUCT = re.compile(r"(?:[Бб]анк|[Пп]риложение|[Сс]ервис)\s+[«\"']?([A-ZА-ЯЁ][A-Za-zА-Яа-яЁё-]+)")
PURPOSE = re.compile(r"(?:для\s+(?:проверк[а-яё]*|подтвержден[а-яё]*|оценк[а-яё]*)|чтобы\s+(?:провер[а-яё]*|подтверд[а-яё]*|оцен[а-яё]*))")
DECISION_DENIED = re.compile(r"решени[а-яё]*\s+(?:сейчас\s+)?(?:нельзя|невозможно)\s+(?:подготовить|принять)|(?:нельзя|невозможно)\s+(?:подготовить|принять)\s+решени[а-яё]*")
DECISION_ALLOWED = re.compile(r"(?:^|[.!?;,\n])\s*(?:(?:да|сейчас|теперь|уже)\s+)?(?:можно|(?:вы\s+)?можете)\s+(?:принимать|принять|подготовить)\s+решени[а-яё]*")

DOCUMENT = re.compile(r"документ[а-яё]*|выписк[а-яё]*|справк[а-яё]*")
NAVIGATION = re.compile(r"открой[а-яё]*|откр[ыо]ть|перейд[а-яё]*|посмотр[а-яё]*|проверь[а-яё]*")
ROLES = {
 "principal":r"сумм[а-яё]*(?:\s+кредит[а-яё]*)?",
 "available_funds":r"совокупн[а-яё]*|суммарн[а-яё]*\s+средств[а-яё]*|доступн[а-яё]*\s+средств[а-яё]*",
 "gap":r"не\s+хват[а-яё]*|дефицит[а-яё]*|нужн[а-яё]*\s+ещ[её]|нужн[а-яё]*\s+дополнительно",
 "payment":r"плат[её]ж[а-яё]*|ежемесячн[а-яё]*",
 "total_payment":r"всего|к возврату|общ[а-яё]*\s+сумм[а-яё]*\s+к возврату",
 "offer":r"оферт[а-яё]*|предложен[а-яё]*",
 "requested":r"запрош[а-яё]*|заявк[а-яё]*",
 "own":r"собственн[а-яё]*\s+средств[а-яё]*|свои[а-яё]*\s+средств[а-яё]*",
 "rate":r"ставк[а-яё]*|(?:^|[^а-яёa-z])под(?:$|[^а-яёa-z])",
 "coverage":r"покрыти[а-яё]*\s+платеж[а-яё]*|покрыти[а-яё]*\s+платёж[а-яё]*",
}

def canonical_dates(text):
    values=set()
    def replace(match):
        raw=match[0]
        try:
            y,m,d=raw.split('-') if '-' in raw else raw.split('.')[::-1]
            normalized=date(int(y),int(m),int(d)).isoformat()
        except ValueError as error:
            raise PlanError("Ungrounded number") from error
        values.add(normalized)
        return normalized
    return DATES.sub(replace,text),values


def quantities(text):
    result=[]
    for match in QUANTITY.finditer(text):
        value=Decimal(re.sub(r"[ \u00a0\u202f]","",match[1]).replace(',','.').replace('−','-'))
        scale=(match[2] or '').casefold();unit=(match[3] or '').casefold()
        if scale.startswith(('млн','миллион')):value*=1000000
        elif scale:value*=1000
        if unit.startswith('руб') or unit=='₽' or scale:unit='rub'
        elif unit=='%' or unit.startswith('процент'):unit='percent'
        elif unit.startswith('мес'):unit='months'
        elif unit.startswith('год') or unit=='лет':unit='months';value*=12
        elif unit.startswith('дн') or unit=='день':unit='days'
        elif unit.startswith('минут'):unit='minutes'
        elif unit.startswith('час'):unit='hours'
        else:unit='number'
        prefix=re.split(r'[.;!?,\n]',text[max(0,match.start()-65):match.start()].casefold())[-1]
        suffix=text[match.end():match.end()+65].casefold()
        relation=re.match(r"\s*(?:[-—–:]\s*|это\s+)",suffix)
        following=re.split(r'[.;!?,\n0-9]',suffix[relation.end():])[0] if relation else ''
        def role_in(part):
            roles=[]
            if unit in ('rub','percent'):
                for role,pattern in ROLES.items():
                    if unit=='rub' and role in ('rate','coverage') or unit=='percent' and role not in ('rate','coverage'):continue
                    for item in re.finditer(pattern,part):roles.append((item.end(),role))
            return max(roles)[1] if roles else ''
        role=role_in(following) or role_in(prefix)
        result.append((value,unit,role))
    return result


def validate_quantities(text,source):
    if any(not ch.isascii() and unicodedata.category(ch).startswith("N") for ch in text):
        raise PlanError("Ungrounded number")
    text,dates=canonical_dates(text);source,source_dates=canonical_dates(source)
    if not dates<=source_dates:raise PlanError("Ungrounded number")
    known=quantities(source);pairs={(value,unit) for value,unit,_ in known}
    by_role={}
    for value,unit,role in known:
        if role:by_role.setdefault((unit,role),set()).add(value)
    for value,unit,role in quantities(text):
        if (value,unit) not in pairs:raise PlanError("Ungrounded number")
        # A payment, rate or explicitly named offer/request cannot borrow another field's value.
        if role and (unit,role) in by_role and value not in by_role[(unit,role)]:
            raise PlanError("Ungrounded financial field")
        if role in ('payment','rate','available_funds') and (unit,role) not in by_role:
            raise PlanError("Ungrounded financial field")


def assertion_key(value):
    negative=bool(re.search(r'\bне\b',value))
    if re.search(r'нуж[а-яё]*|требу[а-яё]*',value):key='required'
    elif re.search(r'провер[а-яё]*',value):key='verified'
    elif re.search(r'одобр[а-яё]*',value):key='approved'
    elif re.search(r'подпис[а-яё]*',value):key='signed'
    elif re.search(r'отклон[а-яё]*|отказ[а-яё]*',value):key='declined'
    elif re.search(r'отправл|отправи|подан|подали',value):key='submitted'
    elif re.search(r'принят',value):key='accepted'
    else:return re.sub(r'ещ[её]\s+','',value).strip()
    return ('not_' if negative else '')+key


def document_purpose(text):
    # Keep a subordinate purpose with its document ("выписка нужна, чтобы проверить…").
    text = re.sub(r",\s*(?=чтобы\s+(?:провер|подтверд|оцен))", " ", text)
    for clause in re.split(r'[.!?;,\n]',text):
        purpose=PURPOSE.search(clause)
        if not purpose or not DOCUMENT.search(clause):continue
        prefix=clause[:purpose.start()]
        if NAVIGATION.search(prefix) or not prefix.strip() and NAVIGATION.search(clause[purpose.end():]):continue
        return True
    return False


def validate_claims(text,source,policy):
    if SELF_ACTION.search(text):raise PlanError("Unsupported completed action")
    if PROTOCOL.search(text):raise PlanError("Implementation details")
    for match in NAMED_PRODUCT.finditer(text):
        if match[1].casefold() not in source.casefold():raise PlanError("Unsupported product or markup")
    lower=text.casefold();trusted=source.casefold()
    score_pattern = policy["private_score_pattern"]
    claimed_scores = {value for _, value in re.findall(score_pattern, text)}
    if claimed_scores and not claimed_scores <= {value for _, value in re.findall(score_pattern, source)}:
        raise PlanError("Ungrounded number")
    if DECISION_DENIED.search(trusted) and DECISION_ALLOWED.search(lower):
        raise PlanError("Contradictory decision permission")
    if re.search(policy["notification_pattern"], lower) and not re.search(policy["notification_pattern"], trusted):
        raise PlanError("Unsupported notification")
    if re.search(policy["staging_denied_pattern"], trusted):
        for clause in re.split(r"[.!?;,\n]|\b(?:но|однако)\b", lower):
            for match in re.finditer(policy["staging_recommendation_pattern"], clause):
                if not negated_command(clause, match):
                    raise PlanError("Contradictory purchase staging")
    # Cyrillic phrasing is free; new implementation names and foreign identifiers are not facts.
    allowed_latin=set(re.findall('[a-z]+',trusted))|{'pdf','png','jpg','jpeg','txt','rub'}
    if any(word not in allowed_latin for word in re.findall('[a-z]+',lower)):
        raise PlanError("Ungrounded vocabulary")
    if document_purpose(lower) and not document_purpose(trusted):raise PlanError("Unsupported document purpose")
    validate_quantities(lower,trusted)
    for index,pattern in enumerate(policy['grounded_patterns']):
        if index in (2,6) or index==3 and not re.search(r'документ|выписк|справк',lower):continue  # Actual commands and numeric values have typed checks.
        candidate=lower
        if index==7:candidate=re.sub(r'лучше\s+(?:уточн[а-яё]*|провер[а-яё]*|обсуд[а-яё]*|откр[а-яё]*)','',candidate)
        supported={assertion_key(v) for v in re.findall(pattern,trusted)}
        if not {assertion_key(v) for v in re.findall(pattern,candidate)}<=supported:
            raise PlanError("Ungrounded assertion or action")


def bound_sentences(text):
    """Keep punctuation and signs. A lowercase word after a period may follow a unit."""
    return re.sub(r"([.!?])\s+([А-ЯЁA-Z])", r"\1\n\2", text).splitlines()


PERIOD_FIRST = re.compile(POLICY["period_word_order"])
PURPOSE_LAST = re.compile(POLICY["purpose_word_order"])
PURPOSE_FIRST = re.compile(POLICY["purpose_first"])
REQUIREMENT_WORDING = re.compile(POLICY["requirement_wording"])
RUBLE_WORDING = re.compile(POLICY["ruble_wording"])


def claim_pairs(sentence):
    # Internal commas can belong to one claim. Try one boundary at a time.
    for boundary in re.finditer(r", (?:а )?|; ", sentence):
        yield sentence[:boundary.start()] + ".", sentence[boundary.end():]


OFFER_AMOUNT_SENTENCE = re.compile(POLICY["offer_amount_sentence"])


def bound_key(text):
    key = " ".join(text.lower().split())
    offer = OFFER_AMOUNT_SENTENCE.fullmatch(key)
    if offer:
        values = quantities(offer[1])
        if len(values) == 1 and values[0][1] == "rub":
            return "offer amount " + str(values[0][0].normalize())
    if re.search(r"[0-9]", key):
        try:
            key, _ = canonical_dates(key)
        except PlanError:
            pass  # Invalid calendar values are rejected separately by validate_quantities.
        def format_rubles(match):
            integer, fraction, unit, following = match.groups()
            ending = following or ("." if unit.endswith(".") else "")
            return integer.replace(" ", "") + "." + (fraction or "").ljust(2, "0") + " ₽" + ending
        key = RUBLE_WORDING.sub(format_rubles, key)
    for original, canonical in POLICY["phrase_equivalents"]:
        key = key.replace(original, canonical)
    key = PERIOD_FIRST.sub(r"\2 за \1.", key)
    key = REQUIREMENT_WORDING.sub(r"нужна \1.", key)
    key = PURPOSE_LAST.sub(r"для продолжения \1 \2.", key)
    key = PURPOSE_FIRST.sub(r"для продолжения \1 \2.", key)
    for noun, obj in POLICY["opening_objects"].items():
        if key == f"начните с открытия {noun}.":
            return f"для продолжения откройте {obj}."
    return key.replace("ё", "е")


def navigation_phrases(action):
    phrases = [template.format(action.label) for template in
               ('Нажмите кнопку «{}».', 'Нажмите на кнопку «{}».', 'Нажмите «{}».', 'Нажмите кнопку {}.')]
    if action.label.startswith("Открыть "):
        phrases.append("Откройте " + action.label.removeprefix("Открыть ") + ".")
    for phrase in phrases:
        yield phrase
        for suffix in POLICY["navigation_suffixes"]:
            yield phrase[:-1] + suffix


def source_bound(text, statements, actions, commands, policy):
    """Accept complete source claims and a small catalog of navigation phrases."""
    allowed = {bound_key(s) for s in policy["neutral_sentences"]}
    targets = {s.target_id for s in statements if s.target_id}
    if len(targets) > 1 and re.search(r"[0-9]", text):
        return any(bound_key(text) == bound_key(v.text) for s in statements for v in s.variants)
    protected = False
    for statement in statements:
        topic = statement.topic
        protected |= statement.id == "s:current-offer" or statement.required or topic in (help_pb2.STATEMENT_TOPIC_OPTION, help_pb2.STATEMENT_TOPIC_AFFORDABILITY)
        for variant in statement.variants:
            pieces = [variant.text]
            for sentence in bound_sentences(variant.text):
                # A number in a later sentence may belong to a product named
                # in the preceding one. Preserve that association in full.
                if not re.search(r"[0-9]", sentence):
                    pieces.append(sentence)
            for piece in pieces:
                allowed.add(bound_key(piece))
                prefixes = policy["sentence_prefixes"]
                if topic == help_pb2.STATEMENT_TOPIC_REQUIREMENT:
                    prefixes = prefixes + policy["requirement_prefixes"]
                allowed.update(bound_key(prefix + piece) for prefix in prefixes)
    if protected:
        allowed.add("условия приведены ниже.")
    for action in actions:
        allowed.update(bound_key(phrase) for phrase in navigation_phrases(action))
    for command in commands:
        if command.label and not command.enabled:
            allowed.update((bound_key(f"{command.label} пока нельзя."),
                            bound_key(f"Кнопка «{command.label}» сейчас недоступна.")))
    return bound_key(text) in allowed or all(
        bound_key(s) in allowed or len(targets) == 1 and
        any(bound_key(left) in allowed and bound_key(right) in allowed for left, right in claim_pairs(s))
        for s in bound_sentences(text))


def validate_text(text, source, limit):
    if not isinstance(text, str) or any(unicodedata.category(c) in ("Cc", "Cf", "Cs") and c not in "\n\t" for c in text):
        raise PlanError("Invalid generated text")
    if any(re.search(p, text.casefold()) for p in POLICY["forbidden_patterns"]):
        raise PlanError("Unsupported product or markup")
    validate_claims(text, source, POLICY)
    if not text.strip() or len(text) > limit:
        raise PlanError("TEXT_LENGTH")
