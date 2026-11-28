import { useState } from "react";
import { PreferencesEditor } from "../../src/pages/client/PreferencesEditor";
import { createRoot } from "react-dom/client";
import { PurchaseGuidance } from "../../src/pages/client/PurchaseGuidance";
import { HelpPanel } from "../../src/components/HelpPanel";
import { setAccessToken } from "../../src/api/http";
import type { BankCase, ClientApplication, DocumentMetadata } from "../../src/api/types";
import bankRecord from "../../../seed/profile-requirements/bank-case-needs-info.json";
import clientRecord from "../../../seed/profile-requirements/application-needs-info.json";
import "../../src/styles.css";
function PreferencesFixture() {
 const [dirty,setDirty]=useState(false);
 return <><PreferencesEditor id="11111111-1111-4111-8111-111111111111" amount={500000000} onDirty={setDirty} onSaved={async()=>{}} /><button disabled={dirty}>Отправить ответ банку</button></>;
}
function NavigationFixture() {
 const [companyOpened,setCompanyOpened]=useState(false);
 return <><section id="help-target-application">Анкета текущей заявки</section><p>{companyOpened ? "Открыт профиль компании" : "Профиль компании не открывался"}</p><HelpPanel applicationId="11111111-1111-4111-8111-111111111111" audience="client" onOpenProfile={()=>setCompanyOpened(true)} /></>;
}
const audience = new URLSearchParams(location.search).get("audience") === "analyst" ? "analyst" : "client";
function DocumentFixture() {
  const [version, setVersion] = useState(1);
  const [, setSession] = useState(0);
  const base = audience === "analyst" ? bankRecord as BankCase : clientRecord as ClientApplication;
  const documents: DocumentMetadata[] = ["09", "10"].map((month, index) => ({
    id: "00000000-0000-4000-8000-00000000000" + index, file_name: index ? "Юг.txt" : "Север.txt", sha256: String(index).repeat(64),
    document_type: "BANK_STATEMENT" as const, uploaded_at: "2026-11-01T00:00:00Z", is_mock: false,
    coverage_period: { from: "2026-" + month + "-01", to: "2026-" + month + (index ? "-31" : "-30") },
  }));
  const agreements = new URLSearchParams(location.search).get("agreements");
  if (agreements === "1" || agreements === "2") {
    for (let i = 0; i < Number(agreements); i++) documents.push({
      ...documents[0], id: "00000000-0000-4000-8000-00000000000" + (i + 2), sha256: String(i + 2).repeat(64),
      document_type: "GUARANTEE_AGREEMENT", file_name: "Гарантия.txt", coverage_period: undefined,
      uploaded_at: "2026-11-0" + (i + 1) + "T00:00:00Z",
    });
  }
  return <><button onClick={() => setVersion(v => v + 1)}>Обновить версию</button>
    <button onClick={() => { setAccessToken("fixture-session"); setSession(n => n + 1); }}>Сменить сессию</button>
    <HelpPanel applicationId={base.id} audience={audience} record={{ ...base, version, documents }} /></>;
}
function SwitchingFixture() {
  const [id, setID] = useState("11111111-1111-4111-8111-111111111111");
  return <><button onClick={() => setID("22222222-2222-4222-8222-222222222222")}>Другая заявка</button>
    <HelpPanel applicationId={id} audience="analyst" /></>;
}
createRoot(document.getElementById("root")!).render(new URLSearchParams(location.search).get("view") === "documents" ? <DocumentFixture /> : new URLSearchParams(location.search).get("view") === "switch" ? <SwitchingFixture /> : new URLSearchParams(location.search).get("view") === "navigation" ? <NavigationFixture /> : new URLSearchParams(location.search).get("view") === "preferences" ? <PreferencesFixture /> : new URLSearchParams(location.search).get("view") === "purchase" ? <PurchaseGuidance applicationId="11111111-1111-4111-8111-111111111111" version={42} offer_id="22222222-2222-4222-8222-222222222222" /> : <HelpPanel applicationId="11111111-1111-4111-8111-111111111111" audience={audience} />);
