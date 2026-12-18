export interface ConversationListProps {
  /** Default profile for new conversations; must be on the server's allowlist. */
  profile?: string;
  /** Allowed profiles for new conversations; when more than one is given, a selector is shown. */
  profiles?: readonly string[];
  selectedId?: string;
  onSelect: (conversationId: string) => void;
  pageSize?: number;
  className?: string;
}
/** Your conversations, newest first, with a button to start a new one. */
export declare function ConversationList({ profile, profiles, selectedId, onSelect, pageSize, className }: ConversationListProps): import("react").JSX.Element;