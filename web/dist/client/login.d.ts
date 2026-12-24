/** What a CLI's login command asks of the user, read from its terminal output. */
export interface LoginPrompt {
  /** The page to sign in on. It is always an https page on one of the given hosts. */
  url?: string;
  /** The one-time code to enter on that page. */
  code?: string;
  /** How long the CLI accepts the code, from when it was printed. */
  codeMinutes?: number;
  /** The CLI gave up waiting, and what it printed before is of no use any more. */
  expired?: true;
  /** The login command ended without a login. The terminal starts it again when it gets RETRY_LOGIN. */
  failed?: true;
  /** The page gives a code that must be typed into the terminal. */
  wantsCode: boolean;
}
/** Sent to the login terminal, it starts a failed login again. */
export declare const RETRY_LOGIN = "\r";
/** Removes the escape sequences of a terminal, so that its output reads as plain text. */
export declare function plainTerminalText(output: string): string;
/**
 * Finds the sign-in page and the one-time code in everything that a login terminal has printed so far.
 * Pass the whole output, not single frames: a frame can end in the middle of a link. What has not arrived
 * completely is left out.
 *
 * The output comes from a container, so it is not trusted: only an https page on exactly one of signInHosts
 * (Provider.signInHosts) is offered as a link.
 */
export declare function readLoginOutput(output: string, signInHosts: readonly string[]): LoginPrompt;