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

/** Output comes from a container, so only these pages are offered as a link. */
const SIGN_IN_HOSTS = ["claude.ai", "claude.com", "platform.claude.com", "auth.openai.com", "accounts.google.com"];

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

function isSignInPage(link: string): boolean {
  if (!URL.canParse(link)) return false;
  const u = new URL(link);
  return u.protocol === "https:" && !u.username && !u.password && !u.port && SIGN_IN_HOSTS.includes(u.hostname);
}

/**
 * Finds the sign-in page and the one-time code in everything that a login terminal has printed so far.
 * Pass the whole output, not single frames: a frame can end in the middle of a link. What has not arrived
 * completely is left out.
 */
export function readLoginOutput(output: string): LoginPrompt {
  const all = plainTerminalText(output);
  const end = [...all.matchAll(/timed out after \d+ minutes?/gi)].at(-1);
  const text = end ? all.slice(end.index + end[0].length) : all;
  const url = [...text.matchAll(/(?<=^|\s)https:\/\/\S+(?=\s)/g)].map((m) => m[0]).findLast(isSignInPage);
  const found = [...text.matchAll(/one-time code([^\n]*)\n\s*([A-Z0-9]{4}-[A-Z0-9]{4,5})(?=\s)/gi)].at(-1);
  const minutes = /expires in (\d+) minutes?/i.exec(found?.[1] ?? "")?.[1];
  return {
    ...(url ? { url } : {}),
    ...(found?.[2] ? { code: found[2] } : {}),
    ...(minutes ? { codeMinutes: Number(minutes) } : {}),
    ...(end && !url ? { expired: true as const } : {}),
    wantsCode: /paste (?:the authorization )?code/i.test(text),
  };
}
