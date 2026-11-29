import assert from "node:assert/strict";
import test from "node:test";
import { cabinetAnswer, cabinetAnswers } from "../src/assistant/cabinetHelp.ts";

const nav = (...paths) => paths.map(to => ({ to, label: to }));

test("document questions from a list direct the user to a case in their own cabinet", () => {
  for (const [role, home] of [["CLIENT", "/cabinet"], ["ANALYST", "/bank"], ["ADMIN", "/bank"]]) {
    const answer = cabinetAnswer(role, home, nav(home), false, "Проверь документы");
    assert.equal(answer.link.to, home);
    assert.match(answer.text, /вопрос о конкретном файле/u);
  }
  const agent = cabinetAnswer("AGENT", "/agent", nav("/agent"), false, "Проверь документы");
  assert.equal(agent.link.to, "/agent/portfolio");
  assert.match(agent.text, /дело/u);
});

test("navigation respects the current page, account navigation and demo features", () => {
  const bank = nav("/bank", "/bank/loans");
  const query = "Где выплаты партнёрам?";
  assert.equal(cabinetAnswer("ANALYST", "/bank", bank, false, query).link, undefined);
  const admin = [...bank, ...nav("/bank/partner-settlements")];
  assert.equal(cabinetAnswer("ADMIN", "/bank", admin, false, query).link.to, "/bank/partner-settlements");
  assert.equal(cabinetAnswer("ADMIN", "/bank", admin, true, query).link, undefined);
  assert.equal(cabinetAnswer("CLIENT", "/cabinet/company", nav("/cabinet", "/cabinet/company"), false, "Что делать дальше").link.to, "/cabinet/company");
  assert.equal(cabinetAnswer("AGENT", "/agent", nav("/agent"), false, "Где кошелёк?").link.to, "/agent/wallet");
  for (const mock of [true, false]) {
    const answer = question => cabinetAnswer("AGENT", "/agent/portfolio", nav("/agent/portfolio"), mock, question);
    assert.equal(answer("Где найти дела агентства?").link?.to, "/agent/portfolio");
    assert.equal(answer("Где посмотреть начисления?").link?.to, "/agent/wallet");
  }
});

test("an unrelated question redirects to manual input, while a compound question keeps both destinations", () => {
  const links = nav("/cabinet", "/cabinet/company");
  const ask = question => cabinetAnswers("CLIENT", "/cabinet", links, false, question);
  assert.deepEqual(ask("Какая сегодня погода?").map(a => a.link), [undefined]);
  assert.match(ask("Какая сегодня погода?")[0].text, /заявкам, документам/u);
  assert.deepEqual(ask("Где увидеть статус заявки и где посмотреть ИНН компании?").map(a => a.link.to), ["/cabinet", "/cabinet/company"]);
});
