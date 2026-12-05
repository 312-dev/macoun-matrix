# Per-chat sending address

iMessage keys a conversation on the address at each end. When someone writes
to one of your addresses and the reply leaves from another, or goes to a
different address of theirs, their phone files it as a separate thread. The
bridge therefore records, for each DM, which of your addresses they last wrote
to and which of theirs they wrote from, and replies the same way. The code is
`pkg/connector/macoun_send_handle.go`.

## Which address a DM sends from

1. An address you picked for the chat, through the provisioning API, the
   `send-from` command, or by replying from your iPhone or Mac with it.
2. Otherwise the address they last wrote to.
3. Otherwise the login's address (`preferred_handle`), which is what every
   chat used before this record existed.

Replies go to the address they last wrote from, when it is still reachable
on iMessage; otherwise to the room's own address as before.

A message from them to a different address clears a pick. Replying from your
iPhone or Mac with the address they wrote to clears it too. Only live messages
count; backfilled history does not change the record.

SMS chats always send from the login's address, and so do groups: a group's
roster already names one of your addresses, and sending from another would
show the others a new member.

## State event

Type `net.graysons.imessage.handles`, state key `""`, sent by the bridge bot
when the content changes. A room without it has no record yet.

```json
{
  "version": 1,
  "service": "iMessage",
  "send_from": "mailto:me@example.com",
  "reason": "addressed",
  "chosen_by": null,
  "addressed": "mailto:me@example.com",
  "their_address": "mailto:them@example.com",
  "available": ["tel:+15550100001", "mailto:me@example.com"],
  "changeable": true
}
```

| Field | Meaning |
|---|---|
| `service` | `iMessage` or `SMS` |
| `send_from` | the address the next reply leaves from; always set |
| `reason` | `chosen`, `addressed`, `default` (nothing known) or `sms` |
| `chosen_by` | with `chosen`: `client` (API or command) or `apple_device`; otherwise `null` |
| `addressed` | your address they last wrote to; `null` when unknown |
| `their_address` | their address they last wrote from; `null` when unknown, and for groups and SMS |
| `available` | your registered addresses, the valid values for `send_from` |
| `changeable` | `false` for SMS chats and groups |

Addresses are `tel:+<E.164>` or `mailto:<lowercase>`.

## Provisioning API

Same authentication as the rest of `/_matrix/provision`: the provisioning
shared secret as a bearer token with `?user_id=`, or the user's own access
token. `{roomID}` is URL-encoded.

- `GET /_matrix/provision/v3/send_handle/{roomID}` returns the content above.
- `PUT /_matrix/provision/v3/send_handle/{roomID}` with
  `{"send_from": "<address>"}` picks one of `available`;
  `{"send_from": null}` returns the chat to automatic. Returns the new
  content and sends the state event.

| Status | `errcode` | When |
|---|---|---|
| 400 | `M_BAD_JSON` | the body is not `{"send_from": ...}` |
| 400 | `NET.GRAYSONS.IMESSAGE.NOT_YOUR_ADDRESS` | `send_from` is not in `available` |
| 409 | `NET.GRAYSONS.IMESSAGE.NOT_CHANGEABLE` | an SMS chat or a group |
| 404 | `M_NOT_FOUND` | not a bridged iMessage room of this login |
| 503 | `NET.GRAYSONS.IMESSAGE.NOT_CONNECTED` | the bridge has not connected to Apple yet |

## Command

In a DM room, `send-from` shows the current address, `send-from <phone or
email>` picks one, and `send-from auto` returns to automatic.
