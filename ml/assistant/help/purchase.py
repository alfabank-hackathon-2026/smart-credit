"""Extract monetary facts from the description and keep their original scope."""

import re
from dataclasses import dataclass
from decimal import Decimal

MAX_MONEY = 9_007_199_254_740_991
_AMOUNT = re.compile(
    r"(?<![\w.,])(?P<sign>[-+−]?)(?P<number>(?:[0-9]{1,3}(?:[ \xa0\u202f][0-9]{3})+|[0-9]+)(?:[.,][0-9]+)?)"
    r"\s*(?:(?P<scale>млрд\.?|миллиард\w*|млн\.?|миллион\w*|тыс\.?|тысяч\w*)"
    r"(?:\s*(?:₽|RUB|руб(?:\.|л(?:ь|я|ей|ём|ем|ю|ями|ях|ям))?))?|₽|RUB|руб(?:\.|л(?:ь|я|ей|ём|ем|ю|ями|ях|ям))?)(?!\w)",
    re.IGNORECASE,
)
_SPLIT = re.compile(
    r"[;!?\n]+|\.(?=\s+[А-ЯЁ])|,(?=\s)|(?<=\s)(?=(?i:из\s+них)\b)|\s+\b(?:а|но)\b\s+"
)
_FOREIGN = re.compile(r"[$€¥£₴]|\b(?:usd|eur|gbp|cny|kzt|byn|uah|aed|chf|inr|доллар\w*|евро|юан\w*|тенге|грив\w*|дирхам\w*|рупи\w*)\b", re.IGNORECASE)
_UNCERTAIN = re.compile(r"\b(?:или|примерно|около|ориентировочно|вместо|не\s+менее|не\s+более|в\s+диапазоне)\b|[~±]")
_BOUND = re.compile(r"(?:\b(?:не|от|до|порядка)\s*|[0-9]\s*[-–—−]\s*|[0-9]\s+)$")
_TOTAL = re.compile(r"\b(?:всего|итого|суммарно|общ\w+\s+(?:сумм\w*|бюджет\w*|стоимост\w*)|вс[яю]\s+закупк\w*|все\s+расход\w*|бюджет\s+закупк\w*|(?:стоимость|смета)\s+всей\s+закупк\w*|полн\w+\s+стоимост\w*)\b")
_NOW = re.compile(r"\b(?:сейчас|сразу|срочно|(?:перв\w*|1(?:-?(?:й|ый|м))?)\s+этап\w*|в\s+начале)\b")
_LATER = re.compile(r"\b(?:позже|потом|(?:втор\w*|2(?:-?(?:й|ой|м))?)\s+этап\w*|отлож\w*|не\s+(?:(?:нуж\w*|требу\w*|обязательно)\s+)?(?:сейчас|сразу)|подождать|после\s+запуска)\b")
_PURCHASE = re.compile(r"\b(?:закуп\w*|смет\w*|оборудован\w*|станок|станк\w*|сто(?:ит|ят)|стоимост\w*|цен[ауы]|приобр\w*|куп\w*|расход\w*|обойд\w*|товар\w*)\b")
_OTHER = re.compile(r"\b(?:банк\w*|кредит\w*|оферт\w*|плат[её]ж\w*|сво[ийхе]\w*\s+средств\w*|собственн\w*\s+средств\w*|остат\w*\s+на\s+счет\w*|долг\w*|лимит\w*)\b")
_SUBTOTAL = re.compile(r"\b(?:в\s+том\s+числе|включая|входит|уже\s+включ\w*|внутри\s+суммы|без\s+ндс|с\s+ндс)\b")
_UNKNOWN_STAGES = re.compile(r"\b(?:пока\s+не\s+реш\w*|ещ[её]\s+не\s+зна\w*|неизвестно|(?:можно|нуж\w*|обязательн\w*)\s+ли)\b")
_UNMARKED = re.compile(
    r"(?<![\w.,])(?:[0-9]{1,3}(?:[ \xa0\u202f][0-9]{3})+|[0-9]{4,})(?!\w|[.,][0-9]|\s*(?:год\w*|г\.))"
)
_SEPARATE_COST = re.compile(r"\b(?:доставк\w*|монтаж\w*|упаковк\w*)\b[^.;,]{0,20}\bотдельно\b")
_UNPRICED_EXTRA = re.compile(
    r"\b(?:цен\w*|стоимост\w*)\s+(?:ещ[её]\s+)?(?:уточня\w*|неизвестн\w*|не\s+зна\w*)\b"
    r"|\b(?:доставк\w*|монтаж\w*|упаковк\w*)\b[^.;,]{0,20}\b(?:нужн\w*|понадоб\w*)\b"
    r"|\b(?:потом|позже|ещ[её]|дополнительно)\s+(?:потребу\w+|понадоб\w+|куп\w+)\b"
)
_INSTALLMENT = re.compile(r"\b(?:аванс\w*|предоплат\w*|задат\w*|рассроч\w*|взнос\w*)\b")
_NOT_ALL_NOW = re.compile(r"\bне\s+(?:(?:нуж\w*|обязательно)\s+)?(?:вс[её]|вся\s+закупка)\s+сразу\b")
_ALL_NOW = re.compile(r"\b(?:вс[яю]\s+закупк\w*\s+(?:нужна\s+|нужно\s+)?сразу|вс[её]\s+сразу|закупк\w*\s+неделим\w*)\b")


@dataclass(frozen=True)
class AmountRef:
    id: str
    kopecks: int
    role: str
    text: str
    choices: tuple[str, ...] = ()


@dataclass(frozen=True)
class Facts:
    refs: tuple[AmountRef, ...] = ()
    all_now: bool = False
    stages_uncertain: bool = False
    additive: bool = False
    all_priced: bool = True

    def budget(self) -> tuple[int | None, int | None]:
        totals = {ref.kopecks for ref in self.refs if ref.role == "TOTAL"}
        if len(totals) > 1:
            return None, None
        parts = [ref for ref in self.refs if ref.role in {"ITEM", "NOW", "LATER"}]
        unresolved = any(ref.role == "UNKNOWN" for ref in self.refs)
        has_installments = any(ref.role == "INSTALLMENT" for ref in self.refs)
        parts_total = sum(ref.kopecks for ref in parts)
        total = next(iter(totals), None)
        if total is None and not unresolved and self.all_priced:
            roles = {ref.role for ref in parts}
            if len(parts) == 1 and parts[0].role == "ITEM":
                total = parts_total
            elif len(parts) > 1 and (self.additive or {"NOW", "LATER"} <= roles):
                total = parts_total
        if total is not None and (total > MAX_MONEY or parts_total > total):
            return None, None
        if (
            self.all_now and self.all_priced and not self.stages_uncertain and not has_installments
            and not any(ref.role == "LATER" for ref in parts)
        ):
            return total, total
        if (
            unresolved or self.stages_uncertain or not self.all_priced or has_installments
            or any(ref.role == "ITEM" for ref in parts)
        ):
            return total, None
        now = sum(ref.kopecks for ref in parts if ref.role == "NOW")
        return total, now if 0 < now <= MAX_MONEY else None


def _kopecks(match: re.Match) -> int | None:
    number = re.sub(r"\s", "", match["number"]).replace(",", ".")
    if len(number) > 22 or match["sign"] in {"-", "−"}:
        return None
    scale = (match["scale"] or "").lower()
    multiplier = (
        1_000_000_000 if scale.startswith(("млрд", "миллиард")) else
        1_000_000 if scale.startswith(("млн", "миллион")) else
        1_000 if scale else 1
    )
    value = Decimal(number) * multiplier * 100
    if value != value.to_integral_value() or not 0 < value <= MAX_MONEY:
        return None
    return int(value)


def _clauses(text: str) -> tuple[list[str], bool]:
    clauses = []
    additive = False
    for clause in _SPLIT.split(text):
        if len(list(_AMOUNT.finditer(clause))) > 1:
            clause_parts = re.split(r"\s+и\s+", clause, flags=re.IGNORECASE)
            if all(_AMOUNT.search(part) for part in clause_parts):
                additive = True
                clauses.extend(clause_parts)
                continue
        clauses.append(clause)
    # Do not infer that other, separately stated amounts belong to the same sum.
    additive = additive and len(list(_AMOUNT.finditer(text))) == len(clauses)
    return clauses, additive


def parse_purchase(text: str) -> Facts:
    if not 0 < len(text.strip()) <= 600 or _FOREIGN.search(text):
        return Facts()
    lowered = text.lower()
    if not _PURCHASE.search(lowered) and not _TOTAL.search(lowered):
        return Facts()
    refs = []
    clauses, additive = _clauses(text)
    unpriced = False
    for clause in clauses:
        matches = list(_AMOUNT.finditer(clause))
        segment = clause.lower()
        if not matches:
            unpriced = unpriced or bool(_UNPRICED_EXTRA.search(segment))
            continue
        if _UNCERTAIN.search(segment) or len(matches) > 1 or _SUBTOTAL.search(segment):
            return Facts()
        match = matches[0]
        if _BOUND.search(segment[:match.start()]):
            return Facts()
        money = _kopecks(match)
        if money is None:
            return Facts()
        named_purchase = bool(_PURCHASE.search(segment))
        later = bool(_LATER.search(segment))
        now = bool(_NOW.search(segment))
        choices = ()
        if _INSTALLMENT.search(segment):
            role = "INSTALLMENT"
        elif _OTHER.search(segment):
            role = "OTHER"
        elif _TOTAL.search(segment):
            role = "TOTAL"
        elif later:
            role = "LATER"
        elif now:
            role = "NOW"
        elif named_purchase:
            role = "ITEM"
        else:
            role = "UNKNOWN"
            choices = ("ITEM", "OTHER", "UNKNOWN")
        ref = f"m{len(refs) + 1}"
        masked = clause[:match.start()] + "[" + ref + "]" + clause[match.end():]
        refs.append(AmountRef(ref, money, role, masked.strip(), choices))
    unmatched = _AMOUNT.sub("", lowered)
    return Facts(
        refs=tuple(refs),
        all_now=bool(_ALL_NOW.search(lowered)) and not _NOT_ALL_NOW.search(lowered),
        stages_uncertain=bool(_UNKNOWN_STAGES.search(lowered)) or any(
            _ALL_NOW.search(question) for question in re.findall(r"[^.!?\n]*\?", lowered)
        ),
        additive=additive,
        all_priced=not (unpriced or _UNMARKED.search(unmatched) or _SEPARATE_COST.search(unmatched)),
    )
