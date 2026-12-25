import { StreamStatus } from "../client/events.js";
export interface TurnStatusProps {
  connection: StreamStatus;
  /** A turn is running. */
  working: boolean;
  /** Cancel was requested and has not taken effect yet. */
  cancelling: boolean;
  /** The turn has shown no output yet. After 15 seconds the line says so. */
  silent?: boolean;
  onCancel: () => void;
  className?: string;
}
/** Connection and progress line, with the Cancel button while a turn runs. */
export declare function TurnStatus({ connection, working, cancelling, silent, onCancel, className }: TurnStatusProps): import("react").JSX.Element;