# Desk phone control

D-PBX can send keys to a desk phone: answer, hold, resume and hang up.
It can also show a text on the screen of the phone. A CRM uses this
through the control API or the CTI server. A user uses it on the user
portal.

## Use

- **Control API:** `POST /api/v1/phones/{user}/{action}`
  ([api.md](api.md)).
- **CTI server:** `AnswerCall`, `HoldCall`, `RetrieveCall`
  ([cti.md](cti.md)).
- **User portal:** the "Desk phone" buttons on `/phone`. When a desk
  pair logged the user in at a hot desk, the buttons control that
  desk phone ([features.md](features.md#desk-pairs)).

## Methods

Each phone uses one method. Set the method that the phone supports.

| Method | Phones | How D-PBX sends the key |
| --- | --- | --- |
| `uacsta` | Yealink, Snom, Grandstream, Fanvil | A SIP INFO with CSTA XML (`application/csta+xml`) to the registered phone. This is the default. |
| `notify` | Many phones | A SIP NOTIFY with the event `talk` (answer, resume) or `hold`. It cannot hang up. |
| `polycom` | Poly VVX and SoundPoint | An HTTP push of a key to `/push` on the phone, with a digest log-in. |
| `cisco` | Cisco IP phones with a web server | An HTTP `CiscoIPPhoneExecute` of a key to `/CGI/Execute`, with a basic log-in. |

The text always goes as a SIP MESSAGE.

## Configuration

```json
"phone_control": {
  "default": {"method": "uacsta"},
  "phones": {
    "301": {"method": "polycom", "user": "Polycom", "password": "push-pass"},
    "302": {"method": "cisco", "user": "admin", "password": "x",
            "keys": {"hangup": "Key:Soft4"}}
  }
}
```

| Field | Meaning |
| --- | --- |
| `default` | The control of the phones that have no entry in `phones` |
| `phones` | The control of each phone, by SIP user |
| `method` | `uacsta`, `notify`, `polycom` or `cisco`. Default `uacsta`. |
| `user`, `password` | The log-in to the web server of the phone (`polycom`, `cisco`) |
| `https` | Set `true` to use `https://` to the phone |
| `keys` | A different key for an action (`polycom`, `cisco`), for example `{"hangup": "Key:Soft4"}` |

## Set up the phones

- **Yealink:** set `features.csta_control.enable = 1`.
- **Snom, Grandstream and Fanvil:** turn on uaCSTA in the settings of
  the account.
- **Poly:** set `apps.push.messageType = 5`, `apps.push.username` and
  `apps.push.password`. Without HTTPS, set
  `apps.push.secureTunnelRequired = 0`.
- **Cisco:** set the authentication URL and a user for the web server
  of the phone.

## Limits

- The keys of `polycom` and `cisco` change with the model and the
  firmware. If a key does not work, set the key of the action in
  `keys`.
- Poly marks the push interface as old. Newer Poly phones also have a
  REST interface. D-PBX does not use it.
- The phone must be registered. D-PBX sends the HTTP request to the
  address that the phone registered from. Thus a phone behind NAT gets
  no HTTP key.
- A 2xx answer tells only that the phone got the key. D-PBX does not
  know the result on the phone.
