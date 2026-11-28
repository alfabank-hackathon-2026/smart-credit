import { createContext, useContext, useLayoutEffect, useRef, type ReactNode } from "react";
import type { DocumentReviewContext } from "./documentReview";

/** These are navigation hints from the open form, never authority to run an operation. */
export type FormStep = { text: string; target?: string };
export type ReviewFormValues = Pick<DocumentReviewContext, "amountKopecks" | "termMonths" | "purpose">;
type FormSnapshot = { steps: readonly FormStep[]; formValues?: ReviewFormValues };
const CurrentSteps = createContext<{ current: FormSnapshot } | null>(null);

export function FormGuidanceScope({ children }: { children: ReactNode }) {
  const steps = useRef<FormSnapshot>({ steps: [] });
  return <CurrentSteps.Provider value={steps}>{children}</CurrentSteps.Provider>;
}

export function FormGuidance({ steps, formValues }: FormSnapshot) {
  const current = useContext(CurrentSteps);
  useLayoutEffect(() => {
    if (!current) return;
    const snapshot = { steps, formValues };
    current.current = snapshot;
    return () => { if (current.current === snapshot) current.current = { steps: [] }; };
  }, [current, steps, formValues]);
  return null;
}

export function useCurrentSteps() {
  return useContext(CurrentSteps);
}

export function isFormGuidanceQuestion(question: string) {
  const q = question.toLocaleLowerCase("ru").replaceAll("ё", "е").replace(/[^\p{L}\p{N}]+/gu, " ").trim();
  return [
    /^(?:(?:подскажи(?:те)?|и|а) )?(?:что (?:(?:мне|нам|теперь) )?(?:делать|сделать)|что теперь|дальше что|(?:какие )?(?:мои |наши )?следующие (?:действия|шаги))$/,
    /что (?:мне |нам |теперь |еще )*(?:(?:делать|сделать) дальше|дальше|осталось (?:заполнить|сделать)|(?:еще )?нужно (?:заполнить|сделать))/,
    /как(?:ой|ов) (?:мой |наш )?следующий шаг|как (?:мне )?продолжить|с чего (?:мне )?начать/,
    /что (?:мне )?заполнить|какие поля (?:я |еще )?(?:пропустил|заполнить|остались)|чего (?:еще )?не хватает (?:для отправки|в (?:заявке|форме))/,
    /(?:почему|из за чего) (?:я )?(?:не могу|нельзя|не получается) (?:отправить|сохранить|продолжить)|почему (?:заявка )?не отправляется|почему кнопка отправки (?:недоступна|неактивна)/,
    /помоги(?:те)? (?:мне )?(?:заполнить (?:заявку|форму)|с (?:заявкой|решением))$/,
  ].some(pattern => pattern.test(q));
}

export function focusHelpTarget(target: HTMLElement) {
  if (target.hasAttribute("data-help-fields")) target = target.querySelector<HTMLElement>('[aria-invalid="true"]') ?? target;
  for (let node: HTMLElement | null = target; node; node = node.parentElement) {
    if (node instanceof HTMLDetailsElement) node.open = true;
  }
  if (!target.matches("input, select, textarea, button, a[href], [tabindex]")) target.tabIndex = -1;
  target.focus({ preventScroll: true });
  target.scrollIntoView({ behavior: window.matchMedia("(prefers-reduced-motion: reduce)").matches ? "instant" : "smooth", block: "center" });
  document.querySelector("[data-assistant-focus]")?.removeAttribute("data-assistant-focus");
  target.setAttribute("data-assistant-focus", "");
  target.addEventListener("blur", () => target.removeAttribute("data-assistant-focus"), { once: true });
}

export function openFormStep(id: string): boolean {
  const target = document.getElementById(id);
  if (target) {
    focusHelpTarget(target);
    return true;
  }
  // Opening the financial editor is navigation. Saving is a separate user action.
  if (id.startsWith("financial-field:")) {
    const section = document.getElementById("info-financials");
    if (!section) return false;
    section.querySelector<HTMLButtonElement>("#financial-open")?.click();
    requestAnimationFrame(() => focusHelpTarget(document.getElementById(id) ?? section));
    return true;
  }
  return false;
}
