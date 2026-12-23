/** What a CLI's login command asks of the user, read from its terminal output. */
export interface LoginPrompt {
  /** The page to sign in on. It is always an https page of a CLI's vendor. */
  url?: string;
  /** The one-time code to enter on that page. */
  code?: string;
  /** How long the CLI accepts the code, from when it was printed. */
  codeMinutes?: number;
  /** The CLI gave up waiting, and what it printed before is of no use any more. */
  expired?: true;
  /** The page gives a code that must be typed into the terminal. */
  wantsCode: boolean;
}
/** Removes the escape sequences of a terminal, so that its output reads as plain text. */
export declare function plainTerminalText(output: string): string;
/**
 * Finds the sign-in page and the one-time code in everything that a login terminal has printed so far.
 * Pass the whole output, not single frames: a frame can end in the middle of a link. What has not arrived
 * completely is left out.
 */
export declare function readLoginOutput(output: string): LoginPrompt;