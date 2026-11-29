import { matchPath } from "react-router-dom";

interface PageGuide {
  path: string;
  question: string;
  answer: string;
  serverOnly?: boolean;
}

// Navigation instructions describe the screen, never a customer's record.
const loanList = { question: "Где посмотреть выданный кредит?", answer: "Выберите кредит в списке. По нажатию на его название откроется карточка обслуживания." };
const loanCard = { question: "Где посмотреть график платежей?", answer: "В открытой карточке найдите раздел «График платежей». Фактические операции перечислены ниже в разделе «Проводки»." };
const statement = { question: "Где посмотреть состав реестра?", answer: "Откройте раздел «Точный состав реестра» на этой странице. Там перечислены записи выбранного периода.", serverOnly: true };
const guides: PageGuide[] = [
  { path: "/cabinet/products", question: "Как сравнить условия кредитов?", answer: "Введите сумму и срок в подборе кредита. В карточках подходящих продуктов нажмите «Подробнее», чтобы сверить условия." },
  { path: "/cabinet/company", question: "Где проверить реквизиты компании?", answer: "В форме «Сведения о бизнесе» выберите форму бизнеса, чтобы увидеть блок «Реквизиты». Налоги и финансовые показатели вынесены в отдельные блоки формы." },
  { path: "/cabinet/assistance", question: "Где посмотреть историю сопровождения?", answer: "Откройте нужный запрос и разверните его историю в карточке сопровождения." },
  { path: "/cabinet/partner-invitation", question: "Как открыть приглашение?", answer: "Откройте полную ссылку от агента и нажмите «Проверить приглашение»." },
  { path: "/cabinet/partner-invitation/:id", question: "Как вернуть папку на исправление?", answer: "Если приглашение ожидает решения, раскройте «Вернуть агенту или отклонить», опишите исправление и нажмите «Вернуть на исправление»." },
  { path: "/cabinet/loans", ...loanList },
  { path: "/cabinet/loans/:id", question: loanCard.question, answer: "Согласованный график находится в разделе «Условия и обеспечение». Если у кредита нет согласованного графика, текущие платежи показаны в разделе «График платежей». Проведённые операции — в разделе «Проводки»." },
  { path: "/bank/loans", ...loanList },
  { path: "/bank/loans/:id", ...loanCard },
  { path: "/bank/intakes/:id", question: "Где посмотреть дозапросы?", answer: "В папке заёмщика найдите раздел «Дозапросы». В нём собраны запросы по позициям этой папки." },
  { path: "/bank/partner-settlements", question: "Где посмотреть реестры за период?", answer: "Выберите расчётный период и найдите раздел «Реестры» за этот период.", serverOnly: true },
  { path: "/bank/partner-settlements/statements/:id", ...statement },
  { path: "/agent/wallet/statements/:id", ...statement },
  { path: "/agent/portfolio/:id", question: "Где посмотреть папку для банка?", answer: "В открытом деле найдите раздел «Папка для банка». В нём собраны материалы для передачи банку." },
  { path: "/agent/wallet", question: "Как открыть квитанцию по сделке?", answer: "В кошельке найдите «Квитанция по привлечённой сделке», введите идентификатор дела и нажмите «Открыть квитанцию»." },
  { path: "/agent/wallet/cases/:id", question: "Как вернуться к начислениям?", answer: "Нажмите «К кошельку» над заголовком квитанции. Журнал рублёвых начислений доступен менеджеру агентства." },
  { path: "/agent/coins", question: "Можно ли перевести монеты в рубли?", answer: "Монеты прежней программы — исторические условные начисления. Перевода в рубли для них нет." },
];

const demoSettlement = { question: "Как посмотреть расчёты в демо?", answer: "Для этого раздела нужно подключение к серверу. В автономном демо расчёты по реестрам недоступны." };

export function guideForPage(pathname: string, mock: boolean, search: string) {
  if (matchPath("/cabinet/assistance", pathname)) {
    const params = new URLSearchParams(search);
    if (!params.has("id") && (params.get("new") === "1" || mock && !params.has("draft"))) {
      return { question: "Что указать для подбора кредита?", answer: "В запросе на подбор можно указать цель, желаемую сумму, срок и описать, на что пойдут деньги." };
    }
  }
  const guide = guides.find(item => matchPath(item.path, pathname));
  return guide?.serverOnly && mock ? demoSettlement : guide;
}

export type PublicHelpPage = "login" | "recovery";
const signIn = "Как войти в кабинет?";
const demo = "Как попробовать демо?";
const restore = "Как восстановить соединение?";

export function publicQuestions(page: PublicHelpPage) {
  return page === "login" ? [signIn, demo] : [restore, signIn];
}

export function publicAnswer(question: string, page: PublicHelpPage) {
  const answers: string[] = [];
  if (/войти|вход|парол|почт|авториз/iu.test(question)) answers.push("На странице входа введите электронную почту и пароль в форму «Вход в кабинет» и нажмите «Войти».");
  if (/демо|сценари|попробовать/iu.test(question)) answers.push("На странице входа раскройте группу в разделе «Попробовать сценарий» и выберите учебный пример.");
  if (/соединени|связ|восстанов|подключ/iu.test(question) && page === "recovery") answers.push("Проверьте подключение к сети и нажмите кнопку повторной попытки под сообщением об ошибке.");
  return answers.join(" ") || "Здесь я могу подсказать, как войти в кабинет. Вопрос о своей заявке можно задать после входа.";
}
