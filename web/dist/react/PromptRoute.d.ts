import { Operation, RouteChoice, Selection } from "../client/routing.js";
import { Choices } from "./RoutePicker.js";
type Mode = "auto" | "quality" | "advanced";
interface RouteFields {
  mode: Mode;
  setMode: (mode: Mode) => void;
  tier: string;
  setTier: (tier: string) => void;
  advanced: RouteChoice;
  setAdvanced: (choice: RouteChoice) => void;
  choices: Choices;
}
/** Keep drafts separate. Only the active mode can put constraints on a request. */
export declare function usePromptRoute(kind: Operation, enabled?: boolean): {
  ready: boolean;
  resolve: () => {
    error?: undefined;
    selection?: undefined;
  } | {
    error: string;
    selection?: undefined;
  } | {
    selection: Selection;
    error?: undefined;
  };
  reload: () => void;
  fields: {
    mode: Mode;
    setMode: import("react").Dispatch<import("react").SetStateAction<Mode>>;
    tier: string;
    setTier: import("react").Dispatch<import("react").SetStateAction<string>>;
    advanced: RouteChoice | {
      tier: string;
    } | {
      tier?: undefined;
    };
    setAdvanced: import("react").Dispatch<import("react").SetStateAction<RouteChoice | undefined>>;
    choices: Choices;
  };
};
export declare function PromptRoute({ fields, disabled, conversation }: {
  fields: RouteFields;
  disabled: boolean;
  conversation?: boolean;
}): import("react").JSX.Element;
export {};