import { describe, expect, it } from "vitest";
import { readLoginOutput } from "./login";

// Taken from Claude Code 2.1.348, Codex 0.177.3 and agy 1.6.1, with other IDs and codes.
const CLAUDE_URL = "https://claude.ai/oauth/authorize?z-AAAA_BBBB-CCCC";
const CLAUDE = `Opening browser to sign in…\r\nIf the browser didn't open, visit:\r\n\u001b]8;;${CLAUDE_URL}\u0007\u001b[94m${CLAUDE_URL}\u001b[39m\u001b]8;;\u0007\r\nPaste code here if prompted > `;
const CODEX =
  "1. Open this link in your browser and sign in to your account\r\n   \u001b[94mhttps://auth.openai.com/codex/device\u001b[0m\r\n\r\n" +
  "2. Enter this one-time code \u001b[90m(expires in 15 minutes)\u001b[0m\r\n   \u001b[94mAB12-CD345\u001b[0m\r\n\r\n";
const AGY_URL = "https://accounts.google.com/o/oauth2/auth?access_type=offline&redirect_uri=https%3A%2F%2Fantigravity.google%2Foauth-callback&state=x";
const HOSTS = ["claude.ai", "auth.openai.com", "accounts.google.com"];
const AGY = `Open this URL in a browser to sign in with Google:\r\n\r\n  ${AGY_URL}\r\n\r\nPaste the authorization code (or full callback URL) and press Enter:\r\n`;

describe("readLoginOutput", () => {
  it.each([
    ["Claude Code", CLAUDE, { url: CLAUDE_URL, wantsCode: true }],
    ["Codex", CODEX, { url: "https://auth.openai.com/codex/device", code: "AB12-CD345", codeMinutes: 15, wantsCode: false }],
    ["agy", AGY, { url: AGY_URL, wantsCode: true }],
    ["nothing yet", "agent@box:~$ claude auth login\r\n", { wantsCode: false }],
  ])("finds what the user must do for %s", (_name, output, want) => {
    expect(readLoginOutput(output, HOSTS)).toEqual(want);
  });

  it("never offers a part of a link or code while the output still arrives", () => {
    for (const [output, url] of [[CLAUDE, CLAUDE_URL], [CODEX, "https://auth.openai.com/codex/device"], [AGY, AGY_URL]] as const) {
      for (let i = 0; i <= output.length; i++) {
        const got = readLoginOutput(output.slice(0, i), HOSTS);
        expect([undefined, url]).toContain(got.url);
        expect([undefined, "AB12-CD345"]).toContain(got.code);
      }
    }
  });

  it("says that the code ran out, until a new one is there", () => {
    const late = CODEX + "Error logging in: device auth timed out after 15 minutes\r\n";
    expect(readLoginOutput(late, HOSTS)).toEqual({ wantsCode: false, expired: true });
    expect(readLoginOutput(late + CODEX.replace("AB12", "ZZ99"), HOSTS)).toMatchObject({ code: "ZZ99-CD345", codeMinutes: 15 });
    expect(readLoginOutput(late + CODEX, HOSTS)).not.toHaveProperty("expired");
  });

  it("says that the login failed, until it was started again", () => {
    const failed = "\r\n[login failed]\r\nPress Enter to try again.\r\n";
    expect(readLoginOutput(CLAUDE + failed, HOSTS)).toEqual({ wantsCode: false, failed: true });
    expect(readLoginOutput(CODEX + "device auth timed out after 15 minutes" + failed, HOSTS)).toEqual({ wantsCode: false, expired: true, failed: true });
    expect(readLoginOutput(CLAUDE + failed + "\r\n" + CLAUDE, HOSTS)).toEqual({ url: CLAUDE_URL, wantsCode: true });
  });

  it("does not take the announcement of a time limit for its end", () => {
    expect(readLoginOutput(CODEX, HOSTS)).not.toHaveProperty("expired");
  });

  it("takes the latest link when the login was started again", () => {
    expect(readLoginOutput(CLAUDE + "\r\n" + CLAUDE.replaceAll("AAAA", "ZZZZ"), HOSTS).url).toBe(CLAUDE_URL.replace("AAAA", "ZZZZ"));
  });

  it.each([
    "https://evil.example/oauth/authorize?x",
    "http://claude.ai/oauth/authorize?x",
    "https://claude.ai.evil.example/x",
    "https://claude.ai@evil.example/x",
    "https://claude.ai:8443/x",
    "javascript:alert(1)//https://claude.ai",
  ])("does not offer %s", (url) => {
    expect(readLoginOutput(`${url}\r\n\u001b]8;;${url}\u0007here\u001b]8;;\u0007\r\n`, HOSTS).url).toBeUndefined();
  });

  it("offers no link of another provider, and none when no host is known", () => {
    expect(readLoginOutput(CLAUDE, ["auth.openai.com"]).url).toBeUndefined();
    expect(readLoginOutput(CLAUDE, [])).toEqual({ wantsCode: true });
  });
});
