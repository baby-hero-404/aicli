import { AccountsClient, ModelCatalog } from "../client/accounts.js";
/** Human-readable explanation for a discovery error class. */
export declare function formatProbeReason(code?: string): string;
export interface AccountModelsProps {
  /** Label shown in accessible names (typically the account label or ID). */
  accountName: string;
  catalog?: ModelCatalog;
  simulated?: boolean;
  canManage: boolean;
  refreshing?: boolean;
  onRefresh?: () => void;
  className?: string;
}
/**
 * Displays the discovered model catalog of one account, its availability/reason when unavailable,
 * and an optional Refresh button. All model names and metadata are rendered strictly as plain text.
 */
export declare function AccountModels({ accountName, catalog, simulated, canManage, refreshing, onRefresh, className }: AccountModelsProps): import("react").JSX.Element;
export interface ModelCatalogViewProps {
  client: AccountsClient;
  refreshKey?: number;
  className?: string;
}
/**
 * Standalone view showing the model catalog for every account the caller is allowed to use,
 * with per-account refresh for accounts the caller manages.
 */
export declare function ModelCatalogView({ client, refreshKey, className }: ModelCatalogViewProps): import("react").JSX.Element;