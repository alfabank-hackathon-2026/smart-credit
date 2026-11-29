export type Participant = "client" | "analyst" | "agent" | "colleague";
export type Scenario = {
  id: string;
  title: string;
  action: string;
  start: Participant;
  participants: Participant[];
};

export const participantNames: Record<Participant, string> = {
  client: "Клиент", analyst: "Аналитик", agent: "Агент", colleague: "Коллега агента",
};

export const scenarios: Scenario[] = [
  { id: "apply", title: "От заявки до выдачи", action: "Заполните условия в черновике. Выписка уже приложена. Примите оферту и подпишите договор.", start: "client", participants: ["client", "analyst"] },
  { id: "offer", title: "Одобрено на запрошенных условиях", action: "Предложение уже в кабинете. Примите условия или откажитесь от них.", start: "client", participants: ["client", "analyst"] },
  { id: "counter-apply", title: "Из черновика к контрпредложению", action: "Отправьте запрос мастерской на 7 млн ₽. Банк предложит 4 млн ₽ на 24 месяца. Сравните условия и подпишите договор.", start: "client", participants: ["client", "analyst"] },
  { id: "counter", title: "Контрпредложение", action: "Сравните запрос на 7 млн ₽ с предложением на 4 млн ₽. Принятые условия можно подписать.", start: "client", participants: ["client", "analyst"] },
  { id: "info", title: "Банк запросил документы", action: "Уточните обязательства и приложите свежую выписку. После ответа банк продолжит рассмотрение.", start: "client", participants: ["client", "analyst"] },
  { id: "review", title: "Заявка на ручном разборе", action: "Возьмите дело в работу. Опубликуйте решение и откройте его от лица клиента.", start: "analyst", participants: ["analyst", "client"] },
  { id: "rejected", title: "Отказ банка", action: "Откройте причину отказа и историю проверки ликвидируемой компании.", start: "client", participants: ["client", "analyst"] },
  { id: "expired", title: "Срок предложения истёк", action: "Посмотрите закрытую заявку и историю оферты.", start: "client", participants: ["client", "analyst"] },
  { id: "cancelled", title: "Заявка отозвана", action: "Посмотрите причину отзыва и последний этап в истории заявки.", start: "client", participants: ["client", "analyst"] },
  { id: "sign", title: "Договор готов к подписи", action: "Предложение уже принято. Подтвердите условия и подпишите договор для выдачи.", start: "client", participants: ["client", "analyst"] },
  { id: "funded", title: "Кредит уже выдан", action: "Посмотрите подписанные условия, сумму выдачи и историю заявки.", start: "client", participants: ["client", "analyst"] },
  { id: "dossier", title: "Агент готовит папку", action: "Проверьте условия и создайте приглашение. Перейдите в кабинет клиента, подтвердите папку и отправьте заявку.", start: "agent", participants: ["agent", "client"] },
  { id: "private", title: "Выписка только для банка", action: "Клиент передаёт выписку напрямую банку. Агент видит ход сбора. После загрузки отправьте заявку и подпишите договор.", start: "client", participants: ["client", "agent", "analyst"] },
  { id: "handoff", title: "Передача дела коллеге", action: "Назначьте коллегу ответственным за папку. Перейдите к коллеге для приглашения, затем к клиенту для подачи и подписи.", start: "agent", participants: ["agent", "colleague", "client"] },
  { id: "delegated", title: "Агент отвечает на запрос", action: "Директор разрешил передать выписку. Загрузите PDF, затем откройте заявку клиента для отправки и подписи.", start: "agent", participants: ["agent", "client", "analyst"] },
  { id: "agent-counteroffer", title: "Встречные условия через агента", action: "Аналитик предлагает условия, агент согласовывает их или возвращает на доработку. После согласования клиент может принять оферту и подписать договор.", start: "analyst", participants: ["analyst", "agent", "client"] },
  { id: "commission", title: "Выдача и комиссия агентства", action: "Откройте квитанцию и кошелёк агентства. В кабинете клиента виден выданный кредит.", start: "agent", participants: ["agent", "client"] },
];

export const isPartnerScenario = (scenario: Scenario) => scenario.participants.includes("agent");
export const localDemoAccounts = import.meta.env?.VITE_LOCAL_DEMO_LOGIN === "true" &&
  typeof window !== "undefined" && ["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname);
export const agentCounterofferDemoPath = "/demo/agent-counteroffer/start/agent";
const path = typeof window === "undefined" ? [] : window.location?.pathname?.split("/") ?? [];
export const activeScenario = path[1] === "demo" ? scenarios.find(s => s.id === path[2]) : undefined;
export const demoBase = activeScenario ? "/demo/" + activeScenario.id : "";
export const demoCachePrefix = activeScenario ? "smart-credit-demo:" + activeScenario.id + ":" : "smart-credit:";
