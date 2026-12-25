# G10 Radar context fill and card actions

Branch `feat/board-links`. Spec: console-api.md ("The radar").

## Scope

Fill session rings clockwise with context use, highlight context at or above 80%, and place Message, Terminal, and eligible Clear input actions beside Open.

## Decisions

Keep context independent from distance, which continues to show work progress. Clamp known context to 0–100%, retain a faint track, use Beacon from 80%, and preserve the ordinary project ring when context is unknown. State the percentage in the card and screen-reader option.

Use existing labelled icon controls and message and terminal flows. Clear input requires an idle reachable session with a pane and the optional `LabAPI.clearInput` capability supplied by the clear-input feature. Its confirmation follows that endpoint's contract, including machine-name confirmation for observed sessions. Builds without the helper omit the action.

## Tests

The Node suite passes boundary, invalid-metric, eligibility, and capability checks. Browser tests use stored context metrics and cover desktop and phone in both themes, card percentages, keyboard Message activation, Terminal links, missing-capability behavior, managed and observed clear confirmations, and refusals that retain the dialog. Screenshots cover context and actions, observed confirmation, and a refused clear.

## Not done

The clear-input endpoint belongs to its separate feature and is not duplicated here. The browser test supplies a local test helper to verify this card's capability and confirmation boundary without sending terminal input. The action becomes available when that feature's API helper is integrated.
