# Shared lines

A shared line is one extension on two or more phones. All phones ring
together. Each phone shows on its line keys when the line is busy. A
user can put a call on hold and take it again on another phone. D-PBX
uses the BroadSoft shared call appearance protocol (SCA), which Poly,
Yealink and Cisco MPP phones use.

## Configuration

Add the user to `shared_lines` in the `channel.sip` settings. The user
must also be a usual SIP user.

```json
"channel.sip": {
  "users": {"301": "line-secret"},
  "shared_lines": {"301": {"appearances": 2}}
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `appearances` | 2 | The number of calls that the line can have at the same time: one for each line key on the phones. 1 to 24. |

Each phone registers the shared user with the password of that user.
Give the device line the setting `shared` = `1` in provisioning
([provisioning.md](provisioning.md)). The Poly VVX template then writes
`reg.N.type="shared"`, and the Yealink template writes
`account.N.shared_line = 1`.

## What the phones see

Each appearance (line key) has a state:

| State | Meaning |
| --- | --- |
| `idle` | No call. |
| `seized` | A phone took the key to call out. |
| `progressing` | A call out from the key rings at the far end. |
| `alerting` | A call in rings all phones. |
| `active` | A call is connected. |
| `held` | A call is on hold. Any phone of the line can take it. |

## How it works

1. Each phone sends REGISTER. For a shared user, D-PBX keeps one
   binding for each phone (by Contact). For a usual user, a new
   REGISTER replaces the old binding.
2. Each phone sends SUBSCRIBE with `Event: call-info`. D-PBX sends a
   NOTIFY with a `Call-Info` header at each change. The header has one
   entry for each appearance that is not idle, and one entry with
   `appearance-index=*` for the idle appearances.
3. A call to the line rings all phones on the first idle appearance.
   Each phone gets its own INVITE. The first phone that answers gets
   the call. The other phones get CANCEL. When no appearance is free,
   the caller gets busy (cause 17).
4. Before a phone calls out, it sends SUBSCRIBE with `Event:
   line-seize` and a `Call-Info` header with `appearance-index`. D-PBX
   gives the key to the first phone. Another phone that asks for the
   same key gets 403. With no index, D-PBX gives the first idle key. A
   seize lasts 15 seconds (at most 120), or until the INVITE.
5. A re-INVITE with `sendonly`, `inactive` or the address 0.0.0.0 puts
   the appearance in `held`. A re-INVITE with `sendrecv` makes it
   `active` again.
6. To take a held call, a phone sends INVITE with the
   `appearance-index` of the held key, or with a `Replaces` header
   (RFC 3891) that names the held call. D-PBX connects the far end to
   the new phone and sends BYE to the old phone. If the far end hung
   up, the new phone gets 404, and the held key stays as it was.

## Limits

- Only a phone that logs in as the shared user can subscribe to its
  `call-info` and `line-seize` events. Other users get 403.
- An INVITE with Replaces also works for a usual user: it takes the far
  end of another call of the same user. A phone cannot take a call of
  another user.
- Barge-in (a second phone joins a connected call) is not supported.
- The `held-private` state is not supported. All holds are public.
- The phones of a line can be on different networks. Each INVITE goes
  out on the network of its phone.
