/** Something the host lets users work on. */
export interface TaskOption {
  /** What the server knows it by. */
  key: string;
  label: string;
}
export interface AskPanelProps {
  /** Tasks that a job may run on. Without any, the panel only answers prompts. */
  tasks?: readonly TaskOption[];
  /** Pin the panel to one workspace job instead of offering the answer/task selector. */
  task?: TaskOption;
  /** An editable starter for an empty prompt. Using it does not submit. */
  examplePrompt?: string;
  className?: string;
}
/** One prompt and its answer, without a conversation: a plain question, or a job on one of the host's tasks. */
export declare function AskPanel({ tasks, task: assigned, examplePrompt, className }: AskPanelProps): import("react").JSX.Element;