import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Avatar, identities } from "./Avatar";
import { Icon } from "./Icon";

const steps = [
  { id: "login", label: "Sign in", group: "Setup", title: "Sign in to aicli", help: "Choose the local user who will own the login, then sign in to a CLI.", demoHelp: "Choose a demo user to explore aicli. Each user has separate chats and preferences." },
  { id: "accounts", label: "Accounts", group: "Setup", title: "Manage accounts", help: "Review private and shared logins. Use the arrows to change their priority within a provider." },
  { id: "models", label: "Models", group: "Setup", title: "Explore models", help: "Compare the models, quality tiers and effort levels available to each account." },
  { id: "ask", label: "Ask", group: "Playground", title: "Ask a question", help: "Start with a prompt alone. Try it again by quality or with a specific model, then compare what you asked for with what answered. No tools or chat history." },
  { id: "run", label: "Run task", group: "Playground", title: "Run a workspace task", help: "Give a CLI one job in a fresh workspace. Unlike Ask, a job can use tools and is never retried automatically." },
  { id: "chat", label: "Chat", group: "Playground", title: "Chat", help: "Start a conversation or reopen one from history. Send a second message to resume the session." },
  { id: "settings", label: "Routing settings", group: "Advanced", title: "Routing settings", help: "Compare your preferences with the effective defaults. Only an administrator can edit the routing policy." },
  { id: "checks", label: "Feature checks", group: "Advanced", title: "Run feature checks", help: "Compare expected and actual results for simulated CLI runs, safety checks and account rotation." },
] as const;

type Step = (typeof steps)[number];
const liveSteps = steps.filter((s) => s.id !== "checks");

export function useGuide(demo: boolean) {
  const [hash, setHash] = useState(location.hash);
  useEffect(() => {
    const change = () => setHash(location.hash);
    window.addEventListener("hashchange", change);
    return () => window.removeEventListener("hashchange", change);
  }, []);
  const available = demo ? steps : liveSteps;
  const step = available.find((s) => hash === `#${s.id}`) ?? steps[0];
  return { available, step };
}

interface GuideProps {
  available: readonly Step[];
  step: Step;
  demo: boolean | undefined;
  name: string;
  onUser: (name: string) => void;
  children: ReactNode;
}

export function Guide({ available, step, demo, name, onUser, children }: GuideProps) {
  const index = available.indexOf(step);
  const prev = available[index - 1];
  const next = available[index + 1];
  const [collapsed, setCollapsed] = useState(false);
  const [dark, setDark] = useState(() => window.matchMedia("(prefers-color-scheme: dark)").matches);
  const menu = useRef<HTMLDivElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  useLayoutEffect(() => {
    document.body.dataset.theme = dark ? "dark" : "light";
    return () => { delete document.body.dataset.theme; };
  }, [dark]);
  useEffect(() => {
    document.title = `${step.label} · aicli examples`;
    heading.current?.focus({ preventScroll: true });
  }, [step]);

  return (
    <div className="app" data-collapsed={collapsed}>
      <aside className="sidebar" id="guide-navigation">
        <a href="#login" className="brand">
          <span className="brand-mark" aria-hidden="true">
            <svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.6" strokeLinecap="round" strokeLinejoin="round">
              <path d="m5 6 6 6-6 6m8 0h6" />
            </svg>
          </span>
          aicli
        </a>
        <nav aria-label="Example steps">
          <ol>
            {available.map((item, i) => (
              <li key={item.id}>
                {available[i - 1]?.group !== item.group && <div className="nav-group">{item.group}</div>}
                <a href={`#${item.id}`} aria-current={step === item ? "step" : undefined}>
                  <Icon name={item.id} size={19} />{item.label}
                  <span className="step-number">{String(i + 1).padStart(2, "0")}</span>
                </a>
              </li>
            ))}
          </ol>
        </nav>
        <div className="landscape" />
        <div className="server"><Icon name="server" /><div>Local server<code>{location.host}</code></div></div>
      </aside>
      <header className="topbar">
        <button type="button" className="icon-button panel-toggle" aria-label="Toggle navigation" aria-controls="guide-navigation" aria-expanded={!collapsed} onClick={() => setCollapsed(!collapsed)}>
          <Icon name="panel" size={20} />
        </button>
        <label className="step-menu">
          <Icon name="menu" size={20} />
          <select aria-label="Example step" value={step.id} onChange={(e) => { location.hash = e.target.value; }}>
            {available.map((item, i) => <option key={item.id} value={item.id}>{i + 1}. {item.label}</option>)}
          </select>
        </label>
        <div className="breadcrumb"><span>Examples</span><Icon name="right" size={15} />{step.label}</div>
        <span className="mode" title={demo === undefined ? "Server mode unknown" : demo ? "Simulated accounts and replies" : "Real CLI calls use your quota"}>
          <Icon name={demo === undefined ? "server" : demo ? "flask" : "run"} size={15} />{demo === undefined ? "Unknown" : demo ? "Simulated" : "Docker"}
        </span>
        <button type="button" className="icon-button theme-toggle" aria-label={`Switch to ${dark ? "light" : "dark"} mode`} onClick={() => setDark(!dark)}>
          <Icon name={dark ? "sun" : "moon"} size={19} />
        </button>
        <button type="button" className="user-toggle" popoverTarget="users" aria-label={`Switch user, current user: ${name}`}>
          <Avatar name={name} /><span className="user-name">{name}</span><Icon name="down" size={15} />
        </button>
        <div ref={menu} popover="auto" id="users">
          {identities.map((identity) => (
            <button key={identity.name} type="button" aria-pressed={identity.name === name} onClick={() => { menu.current?.hidePopover(); onUser(identity.name); }}>
              <Avatar name={identity.name} />{identity.name}
              {identity.name === name && <Icon name="check" />}
            </button>
          ))}
          <a href="#login" onClick={() => menu.current?.hidePopover()}><Icon name="login" />Sign-in options</a>
        </div>
      </header>
      <main key={step.id} className={`page page-${step.id}`}>
        <div className="page-inner">
          <header className="page-heading">
            <div className="progress">Step {index + 1} of {available.length}
              <span aria-hidden="true">{available.map((s, i) => <i key={s.id} data-active={i <= index} />)}</span>
            </div>
            <h1 ref={heading} tabIndex={-1}>{step.title}</h1>
            {demo !== undefined && <p>{demo && "demoHelp" in step ? step.demoHelp : step.help}</p>}
          </header>
          {children}
          <footer className="step-actions">
            {prev ? (
              <a className="back" href={`#${prev.id}`}><Icon name="back" />{prev.label}</a>
            ) : demo !== undefined && (
              <span className="privacy"><Icon name="shield" />{demo ? "No real credentials or quota used" : "Real CLI calls use your quota"}</span>
            )}
            {next ? (
              <a className="next" href={`#${next.id}`}>Continue to {next.label}<Icon name="next" /></a>
            ) : (
              <a className="back" href="#login">Back to start<Icon name="next" /></a>
            )}
          </footer>
        </div>
      </main>
    </div>
  );
}
