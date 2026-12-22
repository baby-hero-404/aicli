import { SettingsScope } from "../client/api.js";
export interface RoutingSettingsEditorProps {
  /** Your own preferences, or the policy for everybody, which only administrators can change. */
  scope: SettingsScope;
  className?: string;
}
/** Shows the settings that apply and where each comes from, and edits those that the user may change. */
export declare function RoutingSettingsEditor({ scope, className }: RoutingSettingsEditorProps): import("react").JSX.Element;