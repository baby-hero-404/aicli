import { TaskOption } from "./AskPanel.js";
export interface ConversationListProps {
  /** Default profile for new conversations; must be on the server's allowlist. */
  profile?: string;
  /** Allowed profiles for new conversations; when more than one is given, a selector is shown. */
  profiles?: readonly string[];
  /**
   * What new conversations can work on, for a server that chooses routes. The profile selectors are then
   * replaced by one for the task and a RoutePicker.
   */
  tasks?: readonly TaskOption[];
  selectedId?: string;
  onSelect: (conversationId: string) => void;
  pageSize?: number;
  className?: string;
}
/**
 * Your conversations, newest first, with a button to start a new one. When the server lists
 * models or effort levels for the chosen profile (GET /profiles), selectors for them appear;
 * a profile without them shows none.
 */
export declare function ConversationList({ profile, profiles, tasks, selectedId, onSelect, pageSize, className }: ConversationListProps): import("react").JSX.Element;