# Tenants

One D-PBX can serve many companies or customers. Each one is a tenant:

- Each tenant has its own SIP domain, for example
  `acme.pbx.example.net`.
- Each tenant has its own users. Two tenants can both have a user 201.
- The calls of a tenant use its own dialplan context.
- A tenant can call out only on its own trunks.
- A user of a tenant cannot call the users of another tenant.

## Set up

Add a `"tenants"` object to the `"sip"` object, and a context for each
tenant. `examples/dpbx-tenants.json` has a full example with two
tenants.

    "sip": {
      "trunks": {
        "acme-pstn": { "host": "sip.example.net", "user": "15551000000", "password": "change-me",
                       "register": true, "context": "acme-incoming" }
      },
      "tenants": {
        "acme": {
          "domain": "acme.pbx.example.net",
          "users": { "201": "change-me-acme-201", "202": "change-me-acme-202" },
          "trunks": ["acme-pstn"]
        }
      }
    },
    "contexts": {
      "acme": {
        "routes": {
          "_2XX": { "app": "app.dial", "args": ["sip:${EXTEN}@acme", "20"] },
          "_1NXXNXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@acme-pstn"] }
        }
      },
      "acme-incoming": {
        "routes": {
          "15551000000": { "app": "app.dial", "args": ["sip:201@acme&sip:202@acme", "30"] }
        }
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `domain` | none | The SIP domain of the phones of the tenant. It is necessary, and each tenant has a different domain. |
| `users` | none | The SIP user name to password |
| `context` | the tenant name | The dialplan context of the calls of the users |
| `trunks` | none | The trunks that the users can call out on |

A tenant name cannot have `@`, `:`, `/` or a space, and cannot be the
name of a trunk. A change to the tenants needs a restart of
`dpbx serve`.

## Phones

Set the phone account of a user of a tenant:

| Setting | Value |
| --- | --- |
| SIP server or domain | The domain of the tenant, for example `acme.pbx.example.net` |
| Outbound proxy | The address of D-PBX, if the domain does not resolve to D-PBX |
| User ID and authentication ID | The user name, for example `201` |
| Password | The password of the user |

D-PBX finds the tenant from the domain: the `To` domain of a REGISTER
or SUBSCRIBE, and the `From` domain of a call. A domain that is not a
tenant domain gives the users of the top-level `users` object.

## Names inside D-PBX

Inside D-PBX, a user of a tenant is `user@tenant`, for example
`201@acme`. Use this name:

- In dial targets: `sip:201@acme`. A target `sip:number@name` is a
  user of a tenant when `name` is a tenant, and a trunk call when
  `name` is a trunk.
- For voicemail boxes: `"201@acme": {}`. The message lamp of the phone
  uses the box of the same name.
- In call pickup, feature codes and the call records. The phone's own
  feature codes use the name of the caller automatically.
- In the control API: `GET /api/v1/registrations` shows `201@acme`.

The names of conference rooms, queues, schedules and parking spaces
are the same for all tenants. Put the tenant name in each one, for
example a room `acme-staff`, and route to it only from the context of
that tenant.

## Walls between tenants

| Caller | Can call |
| --- | --- |
| A user of tenant acme | The users of acme, and the trunks in `trunks` of acme. A call to another target fails with cause 21 (call rejected). |
| A top-level user, a trunk or an app | All users and trunks |

The context of the tenant is the main wall. A user of a tenant can
reach only the routes of its context, and of the contexts that it
includes. Do not include the `local` context of the top-level users in
a tenant context.

An incoming call on a trunk goes to the `context` of the trunk. Set
it to a context of the tenant that owns the trunk.
