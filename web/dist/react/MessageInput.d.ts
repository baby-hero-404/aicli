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
export declare function MessageInput({ onSend, disabled, hint, maxLength, suggestions, className }: MessageInputProps): import("react").JSX.Element;