"use client";

import { useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { cls } from "./MessageList";

export interface MessageInputProps {
  onSend: (message: string) => void | Promise<void>;
  disabled?: boolean;
  /** Why sending is unavailable, shown under the box. */
  hint?: string;
  maxLength?: number;
  /** Shown only while the message box is empty and enabled. */
  suggestions?: readonly string[];
  className?: string;
}

/** A message box. Enter inserts a line break; Ctrl/⌘+Enter or the button sends. */
export function MessageInput({ onSend, disabled = false, hint, maxLength = 8000, suggestions, className }: MessageInputProps) {
  const input = useRef<HTMLTextAreaElement>(null);
  const [value, setValue] = useState("");
  const blank = value.trim() === "";

  async function submit(e?: FormEvent) {
    e?.preventDefault();
    if (disabled || blank) return;
    const text = value;
    setValue("");
    try {
      await onSend(text);
    } catch {
      setValue(text); // keep what the user typed if sending failed
    }
  }

  function onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Enter" && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void submit();
    }
  }

  return (
    <form className={cls("aicli-input", className)} onSubmit={submit}>
      {!disabled && !value && suggestions && suggestions.length > 0 && (
        <div role="group" aria-label="Suggested messages" className="aicli-suggestions">
          {Array.from(new Set(suggestions), (text) => (
            <button
              key={text}
              type="button"
              disabled={text.length > maxLength}
              onClick={() => {
                setValue(text);
                input.current?.focus();
              }}
            >
              {text}
            </button>
          ))}
        </div>
      )}
      <textarea
        ref={input}
        placeholder="Write a message…"
        aria-label="Message"
        value={value}
        maxLength={maxLength}
        disabled={disabled}
        rows={3}
        onChange={(e) => setValue(e.target.value)}
        onKeyDown={onKeyDown}
      />
      <div className="aicli-submit">
        <span className="aicli-hint">{hint ?? "Ctrl / ⌘ + Enter to send"}</span>
        <button type="submit" disabled={disabled || blank}>
          Send
        </button>
      </div>
    </form>
  );
}
