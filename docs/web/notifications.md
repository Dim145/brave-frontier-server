# "Notifications" module (push notifications)

Page `/notifications` of the web admin: the server's push notifications (UnifiedPush and ntfy, [../push-notifications.md](../push-notifications.md)). Code: `internal/webadmin/notifications`.

## What the page shows

- **Health of the relay** in one sentence (`GET /v1/health`), with what to do when it does not answer, and the notifications planned with an announcement ([news.md](news.md)).
- **Write one**: to whom, what it says, its kind, and the notification as a phone shows it. The audience is counted, not guessed: "12 players have registered a phone. 9 would get this notification now. Not the others: 2 are playing, 1 turned this kind off" (`push.Service.Audience`, with the filters of the sending). `/notifications?title=&text=&category=&to=&player=` fills the form.
- **Registered players**: kinds accepted, last notification received, failures.
- **Technical details**, folded: addresses, VAPID public key, queue, counters since startup. The address of a phone is never shown: it grants the right to write to it.
- Without `BF_PUSH`, the page says that the module is off and who turns it on.

## Actions (permission `players.write`)

`POST /notifications/send`:

| `op` | Effect |
|---|---|
| `check` ("Continue") | sends nothing: one sentence to read back, the audience, the test, and the button that says to how many it goes |
| `test` ("Send the test") | to the player `test`, without the "in game" and "per hour" filters; then the check again |
| `edit` ("Change it") | back to the form |
| none ("Send to 9 players") | sent; to all players, `confirm=1` is required (the check page gives it), and the password again when it was entered more than 10 minutes ago (sensitive mode) |

After a sending, the receipt says in words what became of it, per result, and "Say it in the news too" opens `/news/announce` with the same title, text and category; the form starts afresh, so that nothing goes out twice. `POST /notifications/unregister` deletes a player's registration (sensitive mode); the client makes it again at its next launch. A refusal shows the form again with what was typed.

Every send and every unsubscription goes into the audit log (`push.send`, `push.registration.delete`), with the text and the report (queued, filtered…).

The text goes out as is to the phones, without translation. The automatic notifications (gifts, campaigns, friends, raids, new week, restart) have their own texts, in English and in French according to the player's language.

## MCP tools

`push_state` (server.read), `player_push` (players.read), `push_audience` (players.read), `push_send` (players.write, two-step): [mcp.md](mcp.md).
