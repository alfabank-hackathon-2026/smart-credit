
export type Level = "good" | "warn" | "bad" | "info";

export type Hint = {
  id: string;
  level: Level;
  title: string;
  text: string;
  fix?: { label: string; amountKopecks?: number; termMonths?: number };
};

export type HintInput = {
  amountKopecks: number | undefined;
  termMonths: number | undefined;
  rateBps: number | undefined;
  profitKopecks: number | undefined;
  revenueKopecks: number | undefined;
  obligationsKopecks: number | undefined;
  periodMonths: number;
  registeredAt: string | undefined;
  maxPaymentKopecks?: number | null;
  minTerm?: number;
  maxTerm?: number;
  minAmountKopecks?: number;
  today?: Date;
};

export const COVERAGE_MIN = 1.3;

export function monthsBetween(from: string, to: Date): number {
  const d = new Date(from);
  return (to.getUTCFullYear() - d.getUTCFullYear()) * 12 + (to.getUTCMonth() - d.getUTCMonth()) - (to.getUTCDate() < d.getUTCDate() ? 1 : 0);
}

export function loanHints(i: HintInput): Hint[] {
  const hints: Hint[] = [];
  const today = i.today ?? new Date();

  if (i.registeredAt) {
    const age = monthsBetween(i.registeredAt, today);
    if (age < 12) {
      hints.push({
        id: "age",
        level: "bad",
        title: "Бизнесу меньше года",
        text: `С регистрации прошло ${Math.max(age, 0)} мес. Банк учитывает, как давно работает бизнес.`,
      });
    } else {
      hints.push({ id: "age", level: "good", title: "Бизнес работает больше года", text: "Банк учитывает срок работы бизнеса." });
    }
  }

  if (i.profitKopecks === undefined || i.revenueKopecks === undefined) {
    hints.push({
      id: "financials",
      level: "info",
      title: "Нет данных о выручке и прибыли",
      text: "Добавьте их в профиль компании для подсказки по сумме кредита.",
    });
  }

  if (i.profitKopecks !== undefined && i.profitKopecks <= 0) {
    hints.push({
      id: "loss",
      level: "bad",
      title: "Бизнес не показывает прибыль",
      text: "Банк проверит поступления, расходы и платежи по другим кредитам.",
    });
  }

  if (i.amountKopecks && i.termMonths) {
    hints.push({
      id: "schedule",
      level: "info",
      title: "Платежи рассчитает банк",
      text: "Дифференцированный график зависит от дат выдачи и погашения. Максимальный платёж и доступные сумму и срок банк проверит по всему графику с учётом ваших ограничений.",
    });
  }

  if (i.amountKopecks && i.revenueKopecks && i.revenueKopecks > 0) {
    const share = i.amountKopecks / ((i.revenueKopecks * 12) / Math.max(i.periodMonths, 1));
    if (share > 0.5) {
      hints.push({
        id: "revenue",
        level: "warn",
        title: "Сумма — больше половины годовой выручки",
        text: `Кредит составляет ${Math.round(share * 100)}% годовой выручки. Банк может проверить такой запрос дополнительно.`,
      });
    }
  }

  if (i.obligationsKopecks && i.revenueKopecks && i.obligationsKopecks > i.revenueKopecks / 2) {
    hints.push({
      id: "debt",
      level: "warn",
      title: "Крупные действующие кредиты",
      text: "Текущие кредиты больше половины выручки за период. Банк учтёт их платежи при расчёте доступной суммы.",
    });
  }

  const order: Record<Level, number> = { bad: 0, warn: 1, info: 2, good: 3 };
  return hints.sort((a, b) => order[a.level] - order[b.level]);
}
