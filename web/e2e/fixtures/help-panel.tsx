import { useState } from "react";
import { PreferencesEditor } from "../../src/pages/client/PreferencesEditor";
import { createRoot } from "react-dom/client";
import { PurchaseGuidance } from "../../src/pages/client/PurchaseGuidance";
import { HelpPanel } from "../../src/components/HelpPanel";
import "../../src/styles.css";
function PreferencesFixture() {
 const [dirty,setDirty]=useState(false);
 return <><PreferencesEditor id="11111111-1111-4111-8111-111111111111" amount={500000000} onDirty={setDirty} onSaved={async()=>{}} /><button disabled={dirty}>Отправить ответ банку</button></>;
}
function NavigationFixture() {
 const [companyOpened,setCompanyOpened]=useState(false);
 return <><section id="help-target-application">Анкета текущей заявки</section><p>{companyOpened ? "Открыт профиль компании" : "Профиль компании не открывался"}</p><HelpPanel applicationId="11111111-1111-4111-8111-111111111111" audience="client" modes={[{mode:"NEXT_STEP",label:"Что делать дальше"}]} onOpenProfile={()=>setCompanyOpened(true)} /></>;
}
const audience = new URLSearchParams(location.search).get("audience") === "analyst" ? "analyst" : "client";
function SwitchingFixture() {
  const [id, setID] = useState("11111111-1111-4111-8111-111111111111");
  return <><button onClick={() => setID("22222222-2222-4222-8222-222222222222")}>Другая заявка</button>
    <HelpPanel applicationId={id} audience="analyst" modes={[{mode:"REQUIREMENT",label:"Разобрать требование"}]} /></>;
}
createRoot(document.getElementById("root")!).render(new URLSearchParams(location.search).get("view") === "switch" ? <SwitchingFixture /> : new URLSearchParams(location.search).get("view") === "navigation" ? <NavigationFixture /> : new URLSearchParams(location.search).get("view") === "preferences" ? <PreferencesFixture /> : new URLSearchParams(location.search).get("view") === "purchase" ? <PurchaseGuidance applicationId="11111111-1111-4111-8111-111111111111" version={42} offer_id="22222222-2222-4222-8222-222222222222" /> : <HelpPanel applicationId="11111111-1111-4111-8111-111111111111" audience={audience} modes={[{ mode: "NEXT_STEP", label: "Что делать дальше" }]} />);
