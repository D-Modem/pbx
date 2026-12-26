# Chat bridge: Matrix and XMPP

D-PBX can connect its chat to Matrix and to XMPP (Jabber). The bridge
sends these items in the two directions:

- **Chat rooms.** A message to a D-PBX chat room goes to the linked
  Matrix room or XMPP group chat. A message in the linked room goes to
  the members of the D-PBX room. With the two networks, a message from
  one network also goes to the other network.
- **Direct messages.** Each D-PBX user has a puppet account on the
  other network. A message to the puppet goes to the phone of the user.
  The phone gets the message from a contact address, and a reply goes
  back to the sender.
- **Presence.** The status of each user goes to its puppet: available,
  on the phone, do not disturb, a status that the user set, or offline.

The chat rooms of D-PBX are in [presence.md](presence.md#chat-rooms).

## Example

```json
"channel.sip": {
  "chat_rooms": {"sales": ["201", "202", "203"]}
},
"chat_bridge": {
  "state": "/var/lib/dpbx/chat-bridge.json",
  "matrix": {
    "homeserver": "https://matrix.example.org",
    "domain": "example.org",
    "listen": "127.0.0.1:29331",
    "as_token": "<a long random text>",
    "hs_token": "<another long random text>",
    "rooms": {"sales": "!AbCdEf123:example.org"}
  },
  "xmpp": {
    "server": "localhost:5347",
    "domain": "pbx.example.org",
    "secret": "<the component secret>",
    "rooms": {"sales": "sales@conference.example.org"}
  }
}
```

You can use `matrix`, `xmpp` or the two.

## Settings

| Key | Default | Meaning |
| --- | --- | --- |
| `state` | none | A JSON file for the contact addresses, the direct chats and the presence subscriptions. Without it, D-PBX forgets them when it starts again. |
| `matrix.homeserver` | none | The address of the client API of the homeserver |
| `matrix.domain` | none | The server name in the user IDs, for example `example.org` |
| `matrix.listen` | none | The address and port where the homeserver sends the events |
| `matrix.as_token` | none | The token of D-PBX at the homeserver |
| `matrix.hs_token` | none | The token of the homeserver at D-PBX |
| `matrix.bot` | `pbx` | The local part of the bot user |
| `matrix.prefix` | `pbx_` | The local part of a puppet before the number of the user |
| `matrix.rooms` | none | The D-PBX room to the Matrix room ID (`!id:server`). Do not use a room alias. |
| `xmpp.server` | none | The host and component port of the XMPP server |
| `xmpp.domain` | none | The domain of the component |
| `xmpp.secret` | none | The component secret |
| `xmpp.nick` | `D-PBX` | The nick of the bridge in the group chats |
| `xmpp.rooms` | none | The D-PBX room to the address of the group chat |

Keep `as_token`, `hs_token` and `secret` secret.

## Matrix

D-PBX is an application service of the homeserver. Do these steps on
the homeserver:

1. Make a registration file, for example
   `/etc/matrix-synapse/dpbx.yaml`. Use the same tokens as the
   configuration of D-PBX:

   ```yaml
   id: dpbx
   url: http://127.0.0.1:29331
   as_token: "<a long random text>"
   hs_token: "<another long random text>"
   sender_localpart: pbx
   rate_limited: false
   namespaces:
     users:
       - exclusive: true
         regex: "@pbx_.*:example.org"
   ```

2. Add the file to the configuration of the homeserver. For Synapse:

   ```yaml
   app_service_config_files:
     - /etc/matrix-synapse/dpbx.yaml
   ```

3. Start the homeserver again.
4. Invite the bot (`@pbx:example.org`) to each linked room. The bot
   joins the room.

The puppets have these user IDs:

| D-PBX user | Puppet |
| --- | --- |
| `201` | `@pbx_201:example.org` |
| `201@acme` (tenant `acme`) | `@pbx_201=acme:example.org` |

- **Room messages.** A message of a D-PBX user goes to the Matrix room
  from the puppet of the user, with the display name of the user. If
  the puppet cannot join the room, the bot sends the message with the
  name of the user in front.
- **Direct messages.** Start a direct chat with the puppet, for example
  `@pbx_201:example.org`. The puppet joins the chat. The phone of 201
  gets the messages from the contact address `mx_alice_example.org`
  for the user `@alice:example.org`. A reply on the phone goes to the
  direct chat. If a user sends to the contact address first, the
  puppet starts a direct chat.
- **Presence.** Available is `online`. On the phone, do not disturb
  and a status that the user set are `unavailable`, with the status as
  the status message. Offline is `offline`. The homeserver must have
  presence on.

Only text messages go to the phones. Pictures and files do not go.

## XMPP

D-PBX is an external component of the XMPP server (XEP-0114), with its
own domain. Add the component to the XMPP server. For Prosody:

```lua
Component "pbx.example.org"
    component_secret = "<the component secret>"
```

For ejabberd, add a listener with the module `ejabberd_service` on
port 5347, with the domain and the secret. Make sure that the DNS name
of the domain points to the XMPP server, so that other servers can send
to the puppets.

The puppets have these addresses:

| D-PBX user | Puppet |
| --- | --- |
| `201` | `201@pbx.example.org` |
| `201@acme` (tenant `acme`) | `201\40acme@pbx.example.org` |

- **Room messages.** The bridge joins each linked group chat with its
  nick. It sends the messages of D-PBX users with the name of the user
  in front, for example `Bob: lunch?`. The group chat must let the
  bridge join and send.
- **Direct messages.** Send a chat message to the puppet, for example
  `201@pbx.example.org`. The phone of 201 gets it from the contact
  address `xmpp_alice_example.org` for the user `alice@example.org`.
  A reply on the phone goes back to the user.
- **Presence.** Add the puppet to the contacts of the XMPP user. The
  puppet accepts the subscription. Available has no `show`. On the phone
  and do not disturb are `dnd`. A status that the user set is `away`.
  Offline is `unavailable`. The text of the status goes in `status`.

The bridge sends a space each minute to keep the connection. If the
connection stops, the bridge connects again after 1 second, then after
a longer time, to a maximum of 1 minute.

## Contact addresses

A contact address is the address of a remote user on the phones. It
has the prefix `mx_` (Matrix) or `xmpp_` (XMPP), then the user with
each character other than a letter, a digit, `.` or `-` changed to `_`.
If two remote users get the same address, the second address has
`-2` at the end.

- A phone can send to a contact address after the remote user sent a
  message, or after the user started a direct chat with the puppet.
- The team page of the user portal can also send to a contact address.
- With `state`, the contact addresses stay the same after a restart.

## Limits

- D-PBX does not keep a message for a phone that is not registered,
  unless the SIP channel has a `message_store`
  ([presence.md](presence.md#messages-to-a-phone-that-is-offline)).
- A message to a phone can have at most 900 bytes, with the name of the
  sender.
- The presence of the remote users does not go to the phones.
- The bridge has a queue of 256 events. If a network is slow and the
  queue is full, D-PBX ignores new events and writes a warning to the
  log.
