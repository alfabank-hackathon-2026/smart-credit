import type { CurrentUser } from "../api/types";

export interface CabinetLink { to: string; label: string }
export interface CabinetAnswer { text: string; link?: CabinetLink }

interface Topic { words: RegExp; step: string; liveOnly?: boolean }

const topics: Record<string, Topic> = {
  "/cabinet": {
    words: /заявк|черновик|статус|решени|одобр|отказ|предложени/u,
    step: "Откройте нужную заявку. В её карточке видны статус и следующий шаг.",
  },
  "/cabinet/products": {
    words: /подобрать|подбор|оформить|новую заявку|продукт|условия кредита|взять кредит/u,
    step: "Выберите кредит и откройте «Подробнее», чтобы посмотреть условия.",
  },
  "/cabinet/company": {
    words: /инн|реквизит|профил|компани|выручк|налог/u,
    step: "В профиле компании можно сверить ИНН, регистрационные и финансовые сведения.",
  },
  "/cabinet/assistance": {
    words: /агент|сопровожд|рекомендаци/u,
    step: "Откройте запрос на сопровождение, чтобы посмотреть его статус и предложения агента.",
  },
  "/cabinet/loans": {
    words: /график|платеж|транш|остаток|задолженн|погашен|выданн|мои кредит/u,
    step: "Выберите выданный кредит, чтобы посмотреть остаток долга и сведения о платежах.", liveOnly: true,
  },
  "/bank": {
    words: /дело|дела|заявк|очеред|назначен|рассмотр|анализ|решени|статус/u,
    step: "Выберите дело в очереди. В карточке видны материалы заявки и доступные действия.",
  },
  "/bank/loans": {
    words: /график|платеж|долг|погашен|транш|выданн|реестр кредит/u,
    step: "Выберите выданный кредит в реестре, чтобы открыть сведения о долге и платежах.", liveOnly: true,
  },
  "/bank/partner-settlements": {
    words: /партнер|выплат|расчет с|комисси|вознагражден|реестр начислен/u,
    step: "Выберите расчётный период, чтобы посмотреть реестры партнёров и состояние выплат.", liveOnly: true,
  },
  "/agent": {
    words: /назначени|сопровожд|документ|выписк|пакет|рекомендаци/u,
    step: "Выберите нужное сопровождение. В карточке назначения указаны его статус и доступные действия.",
  },
  "/agent/portfolio": {
    words: /портфел|дело|дела|пригласи|клиент/u,
    step: "В портфеле выберите компанию, чтобы открыть её партнёрское дело.", liveOnly: true,
  },
  "/agent/wallet": {
    words: /кошелек|комисси|вознагражден|начислен|выплат|рубл|реестр/u,
    step: "В рублёвом кошельке выберите месячный реестр или запись в журнале начислений.", liveOnly: true,
  },
  "/agent/coins": {
    words: /монет|балл/u,
    step: "Откройте историю монет прежней программы.",
  },
};

const agentLinks = [
  { to: "/agent/portfolio", label: "Дела агентства" },
  { to: "/agent/wallet", label: "Рублёвый кошелёк" },
  { to: "/agent/coins", label: "Исторические монеты" },
];

export function cabinetAnswer(role: CurrentUser["role"], pathname: string, navigation: readonly CabinetLink[], mock: boolean, question: string): CabinetAnswer {
  const links = (role === "AGENT" ? [...navigation, ...agentLinks] : navigation)
    .filter(link => topics[link.to] && !(mock && topics[link.to].liveOnly));
  const query = question.trim().toLocaleLowerCase("ru").replaceAll("ё", "е");
  const home = links[0];
  const current = links.find(link => link.to === pathname) ??
    links.find(link => link !== home && pathname.startsWith(link.to + "/")) ?? home;
  if (role !== "AGENT" && /документ|выписк|вложени|файл/u.test(query) && home) {
    const where = role === "CLIENT" ? "заявку в разделе «Мои заявки»" : "дело в очереди";
    return { text: `Выберите ${where}. В карточке можно открыть вложение или задать помощнику вопрос о конкретном файле.`, link: home };
  }
  // A specific topic such as a repayment schedule takes precedence over general mentions of an application.
  const selected = links.find(link => link !== home && topics[link.to].words.test(query)) ??
    (home && topics[home.to].words.test(query) ? home : undefined) ??
    (/что (?:мне )?делать|с чего начать|следующ|как пользоваться|что дальше|где я/u.test(query) ? current : undefined);
  if (selected) return { text: topics[selected.to].step, link: selected };
  return { text: role === "AGENT" ? "Я помогаю с назначениями и сопровождением клиентов. Что хотите узнать?" :
    role === "CLIENT" ? "Я могу подсказать по заявкам, документам и разделам кабинета. Что вас интересует?" :
      "Я помогаю с делами, документами и работой в кабинете банка. О чём хотите спросить?" };
}

export function cabinetAnswers(role: CurrentUser["role"], pathname: string, navigation: readonly CabinetLink[], mock: boolean, question: string) {
  const parts = question.split(/[?!;]+\s*|(?:,\s*|\s+)(?:и|а)\s+(?=где|как|како|что|сколько)/iu).filter(part => part.trim());
  const answers = (parts.length ? parts : [question]).map(part => cabinetAnswer(role, pathname, navigation, mock, part));
  return answers.filter((answer, index) => answers.findIndex(other => other.text === answer.text) === index);
}
