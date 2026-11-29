export type Participant = "client" | "analyst" | "agent" | "colleague" | "admin";
type Company = "bakery" | "workshop" | "service" | "warehouse" | "closing";
export type Scenario = {
  id: string;
  title: string;
  action: string;
  company: Company;
  start: Participant;
  participants: Participant[];
};

export const participantNames: Record<Participant, string> = {
  client: "Клиент", analyst: "Аналитик", agent: "Агент", colleague: "Коллега агента", admin: "Администратор банка",
};

export function scenarioAccount(s: Scenario, role: Participant) {
  const account = { client: s.company, analyst: "analyst", agent: "agent", colleague: "agent2", admin: "admin" }[role];
  return account + "@demo.local";
}

function direct(id: string, title: string, action: string, company: Company = "bakery"): Scenario {
  return { id, title: "Клиент без агента · " + title, action, company, start: "client", participants: ["client", "analyst"] };
}

function agency(id: string, title: string, action: string, company: Company = "bakery", participants: Participant[] = ["agent", "client"]): Scenario {
  return { id, title, action, company, start: participants[0], participants };
}

const invite = "Создайте приглашение. В роли клиента подтвердите папку, откройте и отправьте заявку.";
const repay = "Клиент запрашивает частичное досрочное погашение на 100 000 ₽, затем полное на остаток. Аналитик подтверждает каждый платёж в карточке кредита.";
export const scenarios: Scenario[] = [
  direct("apply", "Одобрение и погашение", "Отправьте черновик на 1 млн ₽, примите предложение и подпишите договор. Откройте обслуживание кредита. " + repay),
  direct("counter-apply", "Принятие контрпредложения", "Отправьте заявку мастерской на 7 млн ₽. Сравните предложение на 4 млн ₽ и 24 месяца, примите его и подпишите договор.", "workshop"),
  direct("counter", "Отказ от контрпредложения", "Отправьте запрос на 7 млн ₽, дождитесь предложения на 4 млн ₽ и откажитесь от него. Заявка закроется.", "workshop"),
  direct("info", "Запрос документов → одобрение", "Отправьте заявку. В ответ на запрос укажите обязательства 900 000 ₽, приложите учебную выписку и отправьте ответ. Дождитесь предложения.", "service"),
  direct("correct", "Исправление комплекта документов", "В черновике отсутствует выписка. Скачайте учебный PDF, приложите его и отправьте заявку. Дождитесь одобрения."),
  direct("rejected", "Отказ при ликвидации", "Отправьте заявку на 1 млн ₽. Откройте решение с причиной отказа по данным реестра.", "closing"),
  direct("review", "Ручное решение банка", "Отправьте заявку. Аналитик берёт дело в работу, выбирает одобрение, вводит ставку продукта 19% и комментарий. После фиксации решения вернитесь к клиенту. Клиент получает оферту.", "warehouse"),
  direct("cancelled", "Отзыв до решения", "Отправьте заявку склада. Дело требует проверки аналитика. Отзовите заявку до его решения и проверьте историю.", "warehouse"),
  direct("expired", "Истечение срока предложения", "Отправьте заявку и дождитесь оферты. Перейдите к окончанию срока по ссылке сценария. Оферта закроется."),
  direct("line", "Две выборки по кредитной линии", "Подайте заявку на 1 млн ₽, примите оферту и подпишите. Запросите транши на 300 000 и 200 000 ₽. Аналитик подтверждает каждый в карточке кредита. Полностью погасите 500 000 ₽ с подтверждением банка."),
  direct("multiple", "Две независимые заявки", "Откройте обе заявки в списке. Отправьте 1 млн ₽ и 500 000 ₽. Примите первую оферту, откажитесь от второй и проверьте оба результата."),
  agency("dossier", "Агент · Одобрение и подпись клиента", invite + " Клиент принимает оферту и подписывает договор. " + repay, "bakery", ["agent", "client", "analyst"]),
  agency("agent-counteroffer", "Агент · Изменение встречных условий", invite + " Аналитик берёт дело и предлагает 800 000 ₽ на 9 месяцев. Агент запрашивает 12 месяцев. Банк отправляет версию на 900 000 ₽, агент согласует. Клиент принимает итоговую оферту и подписывает.", "workshop", ["agent", "client", "analyst"]),
  agency("agent-info", "Агент · Запрос документов → одобрение", invite + " Клиент отвечает банку: обязательства 900 000 ₽ и новая выписка. После одобрения клиент принимает условия и подписывает.", "service"),
  agency("agent-rejected", "Агент · Отказ при ликвидации", invite + " Клиент увидит причину отказа по данным реестра.", "closing"),
  agency("private", "Клиент агента · Конфиденциальная выписка", "Папка подтверждена директором. Приложите учебный PDF к запросу. Агент видит ход сбора. Клиент отправляет заявку, принимает условия и подписывает.", "bakery", ["client", "agent", "analyst"]),
  agency("delegated", "Агент · Делегированная выписка", "Директор разрешил агенту передать выписку. Ответьте учебным PDF. Клиент отправляет заявку, принимает оферту и подписывает.", "bakery", ["agent", "client", "analyst"]),
  agency("handoff", "Агент · Передача дела коллеге", "Назначьте Ивана ответственным. Коллега приглашает директора. Клиент подтверждает папку, отправляет заявку, принимает оферту и подписывает.", "bakery", ["agent", "colleague", "client"]),
  agency("commission", "Агентство · Вознаграждение и документ заявки на выплату", invite + " Клиент принимает оферту и подписывает. Администратор закрывает период. Агент согласует реестр в кошельке. Администратор запускает выплату. Получите документ в истории реестра, при ошибке повторите скачивание.", "bakery", ["agent", "client", "admin"]),
  agency("commission-retry", "Агентство · Восстановление документа", invite + " Клиент принимает и подписывает. Администратор закрывает период, агент согласует реестр, администратор запускает выплату. В истории документа выберите повторное получение после ошибки формирования.", "bakery", ["agent", "client", "admin"]),
];

export const isPartnerScenario = (scenario: Scenario) => scenario.participants.includes("agent");
export const localDemoAccounts = import.meta.env?.VITE_LOCAL_DEMO_LOGIN === "true" &&
  typeof window !== "undefined" && ["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname);
export const agentCounterofferDemoPath = "/demo/agent-counteroffer/start";
const path = typeof window === "undefined" ? [] : window.location?.pathname?.split("/") ?? [];
export const activeScenario = path[1] === "demo" ? scenarios.find(s => s.id === path[2]) : undefined;
export const demoBase = activeScenario ? "/demo/" + activeScenario.id : "";
export const demoCachePrefix = activeScenario ? "smart-credit-demo:" + activeScenario.id + ":" : "smart-credit:";

// Role links reload the page. Finish pending UI writes before unloading its mock transport.
const pendingActions = new Set<Promise<unknown>>();

export async function trackScenarioAction<T>(action: Promise<T>) {
  if (!activeScenario) return action;
  pendingActions.add(action);
  try {
    return await action;
  } finally {
    pendingActions.delete(action);
  }
}

export function pendingScenarioActions() {
  if (pendingActions.size) return Promise.allSettled([...pendingActions]);
}
