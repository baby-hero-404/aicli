import { ChoiceList, Operation, RouteChoice, Selection } from "../client/routing.js";
export interface Choices {
  /** undefined while the first list is loading, or when it could not be had. */
  list?: ChoiceList;
  error?: string;
  reload: () => void;
  /**
   * Turns names into the keys to send. Parts that are no longer offered are left out and named in `missing`:
   * do not send a choice then, or it silently becomes Auto. Without a list no part is offered.
   */
  resolve: (choice: RouteChoice) => {
    selection: Selection;
    missing: string[];
  };
}
/** Loads what the user may choose, again shortly before the keys expire, and whenever `reload` is called. */
export declare function useChoices(use: Operation, enabled?: boolean): Choices;
/** What to tell the user when `resolve` names missing parts. */
export declare function missingMessage(choices: Choices, missing: string[]): string;
export interface RoutePickerProps {
  choices: Choices;
  value: RouteChoice;
  onChange: (value: RouteChoice) => void;
  /** Offer the models of this provider only, without a choice of provider. */
  provider?: string;
  /** Leave these out: "model" (with quality), "effort", "fallbacks". */
  hide?: readonly string[];
  /** Providers that are not offered. */
  exclude?: readonly string[];
  disabled?: boolean;
  className?: string;
  /** The heading of the group. */
  legend?: string;
}
export declare function ChoiceStatus({ choices: { error, reload }, className }: Pick<RoutePickerProps, "choices" | "className">): import("react").JSX.Element;
/**
 * Selects for quality, provider, model and effort. Each starts on Auto, which leaves the choice to the
 * settings. It only filters what the server offers: whether choices go together is the server's to say.
 */
export declare function RoutePicker({ choices, value, onChange, provider, hide, exclude, disabled, className, legend }: RoutePickerProps): import("react").JSX.Element;