# Presence and team chat

Presence shows if a person is available, away, on the phone or offline.
Team chat sends a text message to one person or to a group of people.
D-PBX uses SIP for both, so the phones and softphones that make calls
also show presence and send messages with the same log-in.

## Presence

A phone or a softphone subscribes to the `presence` event of another
user (RFC 3856). D-PBX sends a PIDF document (RFC 3863) at each change.

D-PBX makes the status from what it knows. The first line that applies
gives the status:

| Condition | `basic` | Note |
| --- | --- | --- |
| No phone of the user is registered | `closed` | `Offline` |
| The user is in a call | `open` | `On the phone` |
| Do not disturb is on | `open` | `Do not disturb` |
| The user published a status, or a calendar set one ([calendars.md](calendars.md)) | as published | as published |
| Any other condition | `open` | `Available` |

A user sets a status with PUBLISH (RFC 3903), for example "In a
meeting". The status lasts for the Expires of the PUBLISH, at most
3600 seconds.

- D-PBX answers with a `SIP-ETag`. A PUBLISH with no body and a
  `SIP-If-Match` header refreshes the status. A wrong tag gets 412.
- A PUBLISH with `Expires: 0` removes the status.
- A user can publish only its own status, and can watch only the users
  of its own tenant.
- D-PBX sends a new document when a phone registers or unregisters,
  when a call starts or ends, and when a status changes. A change of do
  not disturb shows at the next of these changes.

## Messages to a phone that is offline

Without a message store, a message to a user with no registered phone
gets 480. With `message_store`, D-PBX keeps the message, answers 202,
and sends the message when a phone of the user registers again.

```json
"channel.sip": {
  "message_store": "/var/lib/dpbx/messages.json",
  "message_days": 90
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `message_store` | none | The JSON file of the messages that wait. |
| `message_days` | 90 | The days that a message waits. Older messages are deleted. |

A user can have at most 100 messages that wait. A new message then
deletes the oldest one. An SMS that comes in for an offline phone also
waits.

## Chat rooms

A chat room is a name with members. A MESSAGE to the room goes to each
other member. The member gets it from the room, with the name of the
sender in front of the text, for example `201: stand-up in 5`. A reply
goes to the room.

```json
"channel.sip": {
  "chat_rooms": {"sales": ["201", "202", "203"]}
}
```

- Only a member can send to the room. Other users get 403.
- A room message must be `text/plain`. Other types get 415.
- A member that is offline gets the message later, if there is a
  message store.
- For a tenant, use the full user names, for example `"sales@acme":
  ["201@acme", "202@acme"]`.
- The room name must not be the number of a user.
- To link a room to Matrix or XMPP, refer to
  [chat-bridge.md](chat-bridge.md).

## Team page in the user portal

The user portal has a team page at `/phone/team`. The page shows when
the SIP channel is on. A user that logs in to the portal can do these
tasks on the page:

- See the status of each colleague. The lamps use the same colors as
  the switchboard.
- Set a status, for example "In a meeting", for 1 to 12 hours. An empty
  status shows "Available". A PUBLISH from the phone of the user
  replaces the status.
- Send a text message to a colleague or to a chat room of the user.
  The message goes to the phones as a SIP MESSAGE. If a phone is not
  registered, D-PBX holds the message until the phone registers.

The page does not show messages that come in. The phone of the user
shows them. The page does not use SIP over WebSocket.

