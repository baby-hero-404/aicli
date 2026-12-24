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

/** What the login terminal prints when the login command failed (accountapi.LoginFailed). */
const FAILED = "[login failed]";

/** Sent to the login terminal, it starts a failed login again. */
export const RETRY_LOGIN = "\r";

/** Removes the escape sequences of a terminal, so that its output reads as plain text. */
export function plainTerminalText(output: string): string {
  return (
    output
      // eslint-disable-next-line no-control-regex
      .replace(/\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)/g, "")
      // eslint-disable-next-line no-control-regex
      .replace(/\u001b\[[0-9;?]*[ -/]*[@-~]/g, "")
      .replace(/\r\n?/g, "\n")
  );
}

function isSignInPage(link: string, hosts: readonly string[]): boolean {
  if (!URL.canParse(link)) return false;
  const u = new URL(link);
  return u.protocol === "https:" && !u.username && !u.password && !u.port && hosts.includes(u.hostname);
}

/**
 * Finds the sign-in page and the one-time code in everything that a login terminal has printed so far.
 * Pass the whole output, not single frames: a frame can end in the middle of a link. What has not arrived
 * completely is left out.
 *
 * The output comes from a container, so it is not trusted: only an https page on exactly one of signInHosts
 * (Provider.signInHosts) is offered as a link.
 */
export function readLoginOutput(output: string, signInHosts: readonly string[]): LoginPrompt {
  const all = plainTerminalText(output);
  const timeout = [...all.matchAll(/timed out after \d+ minutes?/gi)].at(-1);
  const failure = all.lastIndexOf(FAILED);
  // What was printed before the last attempt ended is of no use any more.
  const text = all.slice(Math.max(timeout ? timeout.index + timeout[0].length : 0, failure < 0 ? 0 : failure + FAILED.length));
  const failed = failure >= 0 && /^\s*(?:Press Enter to try again\.)?\s*$/.test(text);
  const url = [...text.matchAll(/(?<=^|\s)https:\/\/\S+(?=\s)/g)].map((m) => m[0]).findLast((link) => isSignInPage(link, signInHosts));
  const found = [...text.matchAll(/one-time code([^\n]*)\n\s*([A-Z0-9]{4}-[A-Z0-9]{4,5})(?=\s)/gi)].at(-1);
  const minutes = /expires in (\d+) minutes?/i.exec(found?.[1] ?? "")?.[1];
  return {
    ...(url ? { url } : {}),
    ...(found?.[2] ? { code: found[2] } : {}),
    ...(minutes ? { codeMinutes: Number(minutes) } : {}),
    ...(timeout && !url ? { expired: true as const } : {}),
    ...(failed ? { failed: true as const } : {}),
    wantsCode: /paste (?:the authorization )?code/i.test(text),
  };
}
