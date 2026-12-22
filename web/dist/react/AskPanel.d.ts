/** Something the host lets users work on. */
export interface TaskOption {
  /** What the server knows it by. */
  key: string;
  label: string;
}
export interface AskPanelProps {
  /** Tasks that a job may run on. Without any, the panel only answers prompts. */
  tasks?: readonly TaskOption[];
  className?: string;
}
/** One prompt and its answer, without a conversation: a plain question, or a job on one of the host's tasks. */
export declare function AskPanel({ tasks, className }: AskPanelProps): import("react").JSX.Element;