"""Versioned, server-owned prompts. Variable data belongs in the user JSON."""
import json
from pathlib import Path

from proto.assistant import help_pb2

POLICY = json.loads((Path(__file__).resolve().parents[3] / "pkg/assistanthelp/composition-policy.json").read_text())
COMMON_CORE = POLICY["common_core"]
GUIDE_VERSION = "guide-purchase-v2"
CASE_VERSION = "case-focus-v2"
DECISION_VERSION = "decision-style-v2"
GUIDE_PURCHASE = COMMON_CORE + "\n" + POLICY["guide_purchase"]
GUIDE_PURCHASE_ITEMS = COMMON_CORE + "\n" + POLICY["guide_purchase_items"]
CASE_FOCUS = COMMON_CORE + "\n" + POLICY["case_focus"]
DECISION_STYLE = COMMON_CORE + "\n" + POLICY["decision_style"]


def help_prompt(request, limit, finance, correction):
    role = help_pb2.Audience.Name(request.context.audience)
    mode = help_pb2.HelpMode.Name(request.mode).removeprefix("HELP_MODE_")
    blocks = [COMMON_CORE, POLICY["help_contract"], POLICY["roles"][role], POLICY["modes"][mode]]
    if finance:
        blocks.append(POLICY["finance"])
    blocks.append(POLICY["bound_intro"])
    blocks.append(f"Уложи text в {limit} символов.")
    if correction:
        blocks.extend([POLICY["repair"], POLICY["repair_codes"][correction]])
    return "\n".join(blocks)


def selector_prompt(request, can_clarify):
    role = help_pb2.Audience.Name(request.context.audience)
    return "\n".join([COMMON_CORE, POLICY["selector"], POLICY["selector_roles"][role],
                      POLICY["selector_zero"][int(can_clarify)]])
