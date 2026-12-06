# "Notifications" module (push notifications)

Page `/notifications` of the web admin: the server's push notifications (UnifiedPush and ntfy, [../push-notifications.md](../push-notifications.md)). Code: `internal/webadmin/notifications`.

## What the page shows

- **Status**: public ntfy and sending ntfy (reachable or not, through `GET /v1/health`), VAPID public key, number of subscribers, send queue and dropped messages.
- **Counters since startup**, by category (raid, event, gift, friend, server) and by result: queued, accepted by ntfy, unsubscribed (404 or 410), filtered (category disabled by the player), player in game, hourly limit, player without subscription.
- **Subscribers**: player, allowed categories, last update, last successful send, failures and last error, fingerprint of the address (the address itself is never shown: it grants the right to write to the phone).
- Without `BF_PUSH`, the page says the module is disabled.

## Actions (permission `players.write`)

| Action | Effect |
|---|---|
| **Send** to a player | A test notification, without the "in game" and "per hour" filters (the category disabled by the player is still respected). |
| **Send** to all | The same form without a player, with the "I confirm a send to all subscribers" checkbox. |
| **Unsubscribe** | Deletes a player's subscription (sensitive mode). The client makes it again at its next launch. |

Every send and every unsubscription goes into the audit log (`push.send`, `push.registration.delete`), with the text and the report (queued, filtered…).

The text goes out as is to the phones, without translation. The automatic notifications (gifts, campaigns, friends, raids, new week, restart) have their own texts, in English and in French according to the player's language.

## MCP tools

`push_state` (server.read), `player_push` (players.read), `push_send` (players.write, two-step): [mcp.md](mcp.md).
