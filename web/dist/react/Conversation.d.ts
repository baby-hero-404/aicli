export interface ConversationProps {
  conversationId: string;
  /** Optional text to offer as editable drafts, never sent automatically. */
  suggestions?: readonly string[];
  className?: string;
}
/**
 * A chat view for one conversation: history, live output, sending, cancelling and exporting.
 * It opens a single event stream when mounted and keeps it across turns; switching
 * `conversationId` starts over with the new conversation. On a routed conversation it also shows the
 * route, lets a message choose another model or effort, and moves the conversation to another provider.
 */
export declare function Conversation(props: ConversationProps): import("react").JSX.Element;