package admincore

// legacyHoldings maps the inventory names of the releases before 2026-12-06 (posted in the
// "kind" field by a players tab served before the update) to the current ones. Accepted for one
// release: remove this table, and its use in FindHolding, in the release after.
var legacyHoldings = map[string]string{"cle": "key", "medaille": "medal", "jeton": "token", "selecteur": "selector"}
