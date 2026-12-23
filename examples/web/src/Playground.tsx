import { AskPanel, Conversation, ConversationList, RoutingSettingsEditor } from "@aicli/ui/react";
import { useState } from "react";
import { Icon } from "./Icon";

// The only task exposed by this example's aicli.Config.Workspace.
const workspace = { key: "workspace", label: "Workspace" };
const commands = ["/tools", "/slow", "/denied", "/broken", "/auth", "/quota", "/expire"];

const noAccounts = (
  <div className="empty-panel">
    <Icon name="accounts" size={30} />
    <h2>No available accounts</h2>
    <p><a href="#login">Sign in to a CLI</a> or <a href="#accounts">manage existing accounts</a> to continue.</p>
  </div>
);

interface PlaygroundProps {
  step: "ask" | "run" | "chat";
  demo: boolean;
  hasAccounts: boolean;
  selected?: string;
  onSelect: (id: string) => void;
}

export function Playground({ step, demo, hasAccounts, selected, onSelect }: PlaygroundProps) {
  if (step !== "chat") {
    if (!hasAccounts) return noAccounts;
    return step === "ask"
      ? <AskPanel examplePrompt="Compare a queue and a stack using one everyday example for each." />
      : <AskPanel task={workspace} examplePrompt="List the top-level files in this workspace and explain what each one is for." />;
  }
  return (
    <div className="chat-workspace">
      <ConversationList tasks={[workspace]} canCreate={hasAccounts} selectedId={selected} onSelect={onSelect} />
      {selected ? (
        <Conversation conversationId={selected} suggestions={demo ? commands : undefined} />
      ) : !hasAccounts ? noAccounts : (
        <div className="empty-panel">
          <Icon name="chat" size={32} />
          <h2>Start a conversation</h2>
          <p>Start on Automatic, choose a quality tier or set a model in Advanced. Then select <strong>New conversation</strong>.</p>
          {demo && <p>Try <code>/tools</code> for a file read or <code>/slow</code> to test cancellation.</p>}
        </div>
      )}
    </div>
  );
}

export function RoutingSettings({ demo }: { demo: boolean }) {
  const [policy, setPolicy] = useState(false);
  return (
    <>
      <div role="group" aria-label="Settings scope" className="settings-scope">
        <button type="button" aria-pressed={!policy} onClick={() => setPolicy(false)}>My preferences</button>
        <button type="button" aria-pressed={policy} onClick={() => setPolicy(true)}>Routing policy</button>
      </div>
      {demo && <p className="aicli-hint">Simulated settings are discarded when the server stops.</p>}
      <div hidden={policy}><RoutingSettingsEditor scope="preferences" /></div>
      <div hidden={!policy}><RoutingSettingsEditor scope="policy" /></div>
    </>
  );
}
