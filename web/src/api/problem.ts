import type { Problem } from "./types";

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly traceId?: string;
  constructor(status: number, message: string, code?: string, traceId?: string) {
    super(message);
    this.status = status;
    this.code = code;
    this.traceId = traceId;
  }
}

const fallback: Record<number, string> = {
  0: "Нет связи с сервером. Проверьте подключение и повторите.",
  400: "Запрос не принят: проверьте введённые данные.",
  401: "Сессия закончилась. Войдите снова.",
  403: "Это действие недоступно для вашей учётной записи.",
  404: "Запись не найдена или недоступна.",
  409: "Данные успели измениться. Обновите страницу и повторите действие.",
  422: "Не выполнено условие продукта. Проверьте данные заявки.",
  429: "Слишком много попыток. Подождите минуту.",
  501: "Эта операция ещё не подключена на сервере.",
  502: "Сервис временно недоступен. Повторите через минуту.",
  503: "Сервис временно недоступен. Повторите через минуту.",
};

const codeMessages: Record<string, string> = {
  DOCUMENTED_AUTHORITY_REQUIRED: "Для этого дела нет действующего подтверждения полномочий агентства. Попросите аналитика зарегистрировать подписанный документ в разделе «Полномочия агентства», затем повторите действие.",
  SCHEDULE_REOFFER_REQUIRED: "Даты графика устарели. Банк пересчитает условия и направит новое предложение для вашего согласия.",
  PREFERRED_PAYMENT_EXCEEDED: "Платёж превышает максимум клиента. Выберите другой рассчитанный вариант.",
  LINE_SCHEDULE_UNDEFINED: "Без графика траншей нельзя подтвердить максимальный платёж линии.",
  INVALID_GUIDANCE_REQUEST: "Проверьте введённые данные и повторите запрос.",
  INVALID_PURCHASE_BUDGET: "Расходы на первый этап и собственные средства должны укладываться в общий бюджет закупки.",
  OFFER_NOT_AVAILABLE: "Это предложение недоступно для расчёта. Обновите карточку заявки.",
  CONTEXT_STALE: "Данные заявки обновились. Повторите запрос — помощник учтёт свежие сведения.",
  UNSUPPORTED_CATALOG_VERSION: "Версия помощника изменилась. Обновите страницу.",
  HELP_QUEUE_FULL: "Помощник занят. Повторите запрос через несколько секунд.",
  HELP_INVALID_MODEL_OUTPUT: "Ответ помощника не прошёл проверку. Попробуйте уточнить вопрос или повторить запрос.",
  HELP_INCOMPATIBLE: "Помощник временно недоступен. Попробуйте позже.",
  INVALID_HELP_REQUEST: "Помощник не смог разобрать запрос.",
  APPLICATION_NOT_FOUND: "Заявка не найдена или недоступна.",
  ASSESSMENT_NOT_FOUND: "Оценка по заявке ещё не готова.",
  IF_MATCH_REQUIRED: "Данные успели измениться. Обновите страницу.",
  INVALID_IF_MATCH: "Данные успели измениться. Обновите страницу.",
  VERSION_CONFLICT: "Данные успели измениться. Обновите страницу и повторите действие.",
  APPLICATION_VERSION_CONFLICT: "Заявка уже изменена. Обновите карточку и повторите.",
  INVALID_ASSESSMENT_INPUT: "Проверьте введённые параметры: часть значений вне допустимого диапазона.",
  ASSESSMENT_INPUT_NOT_EDITABLE: "Параметры можно менять только в черновике или при запросе данных.",
  RECHECK_NOT_ALLOWED: "Проверьте этап дела и назначенного аналитика перед повторной оценкой.",
  CANDIDATE_NOT_FOUND: "Банк принимает только вариант из актуального расчёта. Выберите его в списке расчётных вариантов.",
  ASSESSMENT_STALE: "Оценка устарела. Пересчитайте её и выберите вариант заново.",
  ASSESSMENT_REQUIRED: "По делу ещё нет оценки денежного потока.",
  UNAUTHORIZED: "Сессия закончилась. Войдите снова.",
  FORBIDDEN: "Это действие недоступно для вашей учётной записи.",
};

type ServiceProblem = Pick<Problem, "status" | "title" | "code" | "detail"> & { trace_id?: string };

function isProblem(value: unknown): value is ServiceProblem {
  if (typeof value !== "object" || value === null) return false;
  const p = value as Record<string, unknown>;
  return typeof p.status === "number" && Number.isInteger(p.status) && typeof p.title === "string" &&
    typeof p.code === "string" && (p.trace_id === undefined || typeof p.trace_id === "string") &&
    (p.detail === undefined || typeof p.detail === "string");
}

export function toApiError(error: unknown, response?: Response): ApiError {
  if (error instanceof ApiError) return error;
  const status = response?.status ?? 0;
  if (isProblem(error)) {
    const codeOnly = !error.detail && error.title === error.code;
    const tail = error.detail?.match(/\b([A-Z][A-Z_]{3,})$/)?.[1];
    const known = tail ? codeMessages[tail] : undefined;
    const message = codeOnly ? (codeMessages[error.code] ?? fallback[error.status] ?? "Ошибка") : known || error.detail || error.title || fallback[error.status] || "Ошибка";
    return new ApiError(status || error.status, message, error.code, error.trace_id);
  }
  return new ApiError(status, fallback[status] ?? (status >= 500 ? fallback[503] : "Не удалось выполнить действие."));
}

type Result<T> = { data?: T; error?: unknown; response: Response };

export async function call<T>(request: Promise<Result<T>>): Promise<T> {
  let result: Result<T>;
  try {
    result = await request;
  } catch (error) {
    if (error instanceof SyntaxError) throw new ApiError(502, "Сервер вернул некорректный JSON. Повторите позже.");
    throw toApiError(error);
  }
  if (!result.response.ok) throw toApiError(result.error, result.response);
  if (result.response.status !== 204 && result.response.status !== 205 &&
      (result.data === undefined || result.data === null || typeof result.data !== "object")) {
    throw new ApiError(502, "Сервер вернул некорректный ответ. Повторите позже.");
  }
  return result.data as T;
}

export function assertPage<T extends { items: unknown[]; next_cursor?: string | null }>(page: T): T {
  if (!Array.isArray(page.items) || (page.next_cursor != null && typeof page.next_cursor !== "string")) {
    throw new ApiError(502, "Сервер вернул некорректный список. Повторите позже.");
  }
  return page;
}

export function errorMessage(error: unknown): string {
  return error instanceof ApiError ? error.message : toApiError(error).message;
}
