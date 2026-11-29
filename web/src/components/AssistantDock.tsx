import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState,
  type CSSProperties, type KeyboardEvent, type MouseEvent, type PointerEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { matchPath, useLocation } from "react-router-dom";
import { ErrorNote } from "./ui";
import type { PublicHelpPage } from "../assistant/pageHelp";
import { CabinetHelp } from "./CabinetHelp";
import "./assistantDock.css";
import { useCabinetQuestion } from "../assistant/cabinetQuestion";

type DialogControls = { open: boolean; onClose: () => void };
type AssistantHost = DialogControls & {
  target: HTMLDivElement | null;
  setPagePanel: (active: boolean) => void;
};

const Host = createContext<AssistantHost | null>(null);

// The page owns its application data and form context. The shared dialog owns focus and visibility.
export function PageHelp({ children }: { children: (controls: DialogControls) => ReactNode }) {
  const host = useContext(Host);
  const setPagePanel = host?.setPagePanel;
  useLayoutEffect(() => {
    setPagePanel?.(true);
    return () => setPagePanel?.(false);
  }, [setPagePanel]);
  return host?.target ? createPortal(children(host), host.target) : null;
}

function isHelpBackdrop(event: MouseEvent<HTMLDialogElement>) {
  if (event.target !== event.currentTarget) return false;
  const { left, right, top, bottom } = event.currentTarget.getBoundingClientRect();
  return event.clientX < left || event.clientX >= right || event.clientY < top || event.clientY >= bottom;
}

export function PageHelpError({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  return <PageHelp>{dialog => <div className="case-help-demo">
    <div className="case-help-header"><h2>Помощник</h2>
      <button type="button" className="btn btn-quiet case-help-close" aria-label="Закрыть" onClick={dialog.onClose}>×</button>
    </div>
    <ErrorNote error={error} onRetry={onRetry} />
  </div>}</PageHelp>;
}

export function PublicAssistant({ page, children }: { page: PublicHelpPage; children: ReactNode }) {
  return <div className="app"><AssistantDock publicPage={page} navigation={[]} expectsPageHelp={false}>{children}</AssistantDock></div>;
}

export function AssistantDock({ children, navigation, expectsPageHelp, publicPage }: {
  children: ReactNode; expectsPageHelp: boolean; navigation: readonly { to: string; label: string }[]; publicPage?: PublicHelpPage;
}) {
  const { pathname, search } = useLocation();
  const dialog = useRef<HTMLDialogElement>(null);
  const [target, setTarget] = useState<HTMLDivElement | null>(null);
  const [hasPagePanel, setPagePanel] = useState(false);
  const [open, setOpen] = useState(false);
  const [pointerFocus, setPointerFocus] = useState(false);
  useEffect(() => {
    if (!pointerFocus) return;
    const restoreKeyboardRing = () => setPointerFocus(false);
    window.addEventListener("keydown", restoreKeyboardRing, true);
    return () => window.removeEventListener("keydown", restoreKeyboardRing, true);
  }, [pointerFocus]);
  const [size, setSize] = useState<{ width: number; height: number }>();
  const drag = useRef<{ pointerId: number; x: number; y: number; width: number; height: number } | null>(null);
  const pressedBackdrop = useRef(false);
  const handoff = useCabinetQuestion();
  const pending = handoff?.pending;
  useLayoutEffect(() => {
    if (expectsPageHelp && pending && !dialog.current?.open) {
      dialog.current?.showModal();
      setOpen(true);
    }
  }, [expectsPageHelp, pending]);
  const loading = expectsPageHelp && !hasPagePanel;
  const close = useCallback(() => dialog.current?.close(), []);
  const host = useMemo(() => ({ target, open, onClose: close, setPagePanel }), [target, open, close]);

  function startResize(event: PointerEvent<HTMLButtonElement>) {
    if (!event.isPrimary || event.button !== 0 || !dialog.current) return;
    const { width, height } = dialog.current.getBoundingClientRect();
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = { pointerId: event.pointerId, x: event.clientX, y: event.clientY, width, height };
  }

  function resize(event: PointerEvent<HTMLButtonElement>) {
    if (drag.current?.pointerId !== event.pointerId) return;
    const { x, y, width, height } = drag.current;
    setSize({
      width: Math.max(0, width + x - event.clientX),
      height: Math.max(0, height + y - event.clientY),
    });
  }

  function resizeWithKeyboard(event: KeyboardEvent<HTMLButtonElement>) {
    if (!dialog.current) return;
    const { width, height } = dialog.current.getBoundingClientRect();
    const step = 24;
    switch (event.key) {
      case "ArrowLeft": setSize({ width: width + step, height }); break;
      case "ArrowRight": setSize({ width: Math.max(0, width - step), height }); break;
      case "ArrowUp": setSize({ width, height: height + step }); break;
      case "ArrowDown": setSize({ width, height: Math.max(0, height - step) }); break;
      default: return;
    }
    event.preventDefault();
  }

  const loanDetails = !!matchPath("/cabinet/loans/:id", pathname);
  const trigger = (
    <button type="button" className="btn btn-secondary case-help-trigger" data-loan-details={loanDetails || undefined}
      disabled={loading} aria-busy={loading || undefined} aria-haspopup="dialog" aria-expanded={open}
      aria-controls="workspace-assistant" data-pointer-focus={pointerFocus || undefined}
      onClick={event => {
        setPointerFocus(event.detail > 0);
        event.currentTarget.focus({ preventScroll: true });
        dialog.current?.showModal();
        setOpen(true);
      }}>
      Помощник
    </button>
  );
  return (
    <Host.Provider value={host}>
      {loanDetails && trigger}
      {children}
      {!loanDetails && trigger}
      <dialog ref={dialog} id="workspace-assistant" className="case-help-dialog" aria-label="Помощник" data-resized={size ? "" : undefined}
        style={size ? { "--case-help-width": `${size.width}px`, "--case-help-height": `${size.height}px` } as CSSProperties : undefined}
        data-pointer-focus={pointerFocus || undefined}
        onPointerDownCapture={() => setPointerFocus(true)}
        onPointerDown={event => { pressedBackdrop.current = event.isPrimary && event.button === 0 && isHelpBackdrop(event); }}
        onClick={event => {
          if (pressedBackdrop.current && isHelpBackdrop(event)) close();
          pressedBackdrop.current = false;
        }}
        onClose={() => { if (pending) handoff?.consumed(); drag.current = null; pressedBackdrop.current = false; setOpen(false); }}>
        <div className="case-help-content">
          <div className="case-help-slot" ref={setTarget} />
          {loading && <p className="case-help-demo" role="status">Загружаем данные заявки…</p>}
          {!expectsPageHelp && !hasPagePanel && <CabinetHelp key={pathname === "/cabinet/assistance" ? search : pathname} open={open} onClose={close} navigation={navigation} publicPage={publicPage} />}
        </div>
        <button type="button" className="case-help-resize" aria-label="Изменить размер окна" aria-describedby="case-help-resize-hint"
          title="Изменить размер окна" onPointerDown={startResize} onPointerMove={resize}
          onLostPointerCapture={event => { if (drag.current?.pointerId === event.pointerId) drag.current = null; }}
          onKeyDown={resizeWithKeyboard} />
        <span id="case-help-resize-hint" className="visually-hidden">
          Стрелки влево и вправо меняют ширину, вверх и вниз — высоту.
        </span>
      </dialog>
    </Host.Provider>
  );
}

