import type { HelpResponse } from "../api/types";

export const blockTitle: Record<string, string> = {
  BLOCK_KIND_DETAILS: "Подробнее",
  BLOCK_KIND_LIMITATIONS: "Ограничения",
  BLOCK_KIND_NEXT_STEPS: "Что сделать",
  BLOCK_KIND_CHANGES: "Что изменилось",
  BLOCK_KIND_COMPARISON: "Сравнение",
};

type Block = NonNullable<HelpResponse["blocks"]>[number];

export function tidyBlocks(blocks: Block[]): { block: Block; title?: string }[] {
  const merged: Block[] = [];
  const limits: NonNullable<Block["items"]> = [];
  const seenText = new Set<string>();
  const limitText = new Set<string>();
  for (const block of blocks) {
    for (const item of block.items ?? []) {
      if (item.statement_id !== "limitations" && block.kind !== "BLOCK_KIND_LIMITATIONS") continue;
      if (item.text && !limitText.has(item.text)) {
        limits.push(item);
        limitText.add(item.text);
      }
    }
  }
  for (const b of blocks) {
    const items = (b.items ?? []).filter((item) => {
      if (!item.text || limitText.has(item.text) || seenText.has(item.text)) return false;
      seenText.add(item.text);
      return true;
    });
    if (!items.length) continue;
    const same = merged.find((m) => m.kind === b.kind);
    if (same) same.items = [...(same.items ?? []), ...items];
    else merged.push({ ...b, items });
  }
  if (limits.length) merged.push({ kind: "BLOCK_KIND_LIMITATIONS", items: limits });
  return merged.map((block, i) => ({
    block,
    title: i === 0 && block.kind === "BLOCK_KIND_DETAILS" ? undefined : block.kind && blockTitle[block.kind],
  }));
}
