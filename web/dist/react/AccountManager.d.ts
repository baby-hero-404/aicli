import { AccountsClient, Provider } from "../client/accounts.js";
export interface AccountManagerProps {
  /** A client for the host's account API (createAccountsClient). */
  client: AccountsClient;
  /**
   * Opens the host's login terminal with a ticket from the account API. Without it, browser
   * login is not offered; import and API key still are.
   */
  onStartLogin?: (login: {
    ticket: string;
    accountId: string;
    profile: string;
    provider: Provider;
  }) => void;
  /** Change it to reload the list, for example after a terminal login ended. */
  refreshKey?: number;
  /** Omit actions the host does not offer, or the catalog when shown separately. */
  hide?: readonly ("login" | "check" | "catalog")[];
  className?: string;
}
/** "1 h 5 min", "3 min 20 s", "12 s". */
export declare function formatRemaining(ms: number): string;
/**
 * Lists the accounts the caller may see, by tab (their own, group, global, and for an
 * administrator other users' private ones) and by provider, with their state and the actions
 * the caller is allowed: reorder, check, re-login, clear cooldown, enable or disable, change
 * access, restrict models, delete, and add an account.
 */
export declare function AccountManager({ client, onStartLogin, refreshKey, hide, className }: AccountManagerProps): import("react").JSX.Element;