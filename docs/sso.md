# Single sign-on and SCIM

D-PBX can use the identity provider of your company:

- **Single sign-on.** The administrators log in to the web GUI with
  their company account (OpenID Connect). The users can also log in to
  the user portal (`/phone`) with it. Microsoft Entra ID, Google
  Workspace, Okta, Keycloak, Authentik, Auth0 and other OpenID Connect
  providers can do this.
- **SCIM.** The directory makes, changes, disables and removes the
  extensions of its users. When a person joins the company, the person
  gets an extension; when the person leaves, the extension stops.

The log-in with the password of `"web"` stays, so that you can log in
when the identity provider is not available.

## Single sign-on

1. At the identity provider, make a web application (a "client"). Set
   the redirect URI to the address of the GUI followed by
   `/sso/callback`, for example
   `https://pbx.example.com/sso/callback`.
2. Add `"sso"` to the `"web"` object:

```json
"web": {
  "password_hash": "$2a$10$...",
  "acme": true,
  "sso": {
    "issuer": "https://login.microsoftonline.com/<tenant-id>/v2.0",
    "client_id": "<application-id>",
    "client_secret": "<secret>",
    "base_url": "https://pbx.example.com",
    "label": "Log in with Microsoft",
    "admin_groups": ["<group-id-of-the-pbx-admins>"],
    "portal": true
  }
}
```

3. Restart D-PBX. The log-in page shows the button.

| Key | Default | Meaning |
| --- | --- | --- |
| `issuer` | none | The issuer URL. D-PBX reads `<issuer>/.well-known/openid-configuration`. |
| `client_id`, `client_secret` | none | The client of step 1 |
| `base_url` | none | The address of the GUI as the browser sees it |
| `label` | `Log in with single sign-on` | The text of the button |
| `scopes` | none | More scopes. D-PBX always asks for `openid email profile`. |
| `user_claim` | `email` | The claim that names the user. Without it, D-PBX uses `email`, then `preferred_username`, then `sub`. |
| `groups_claim` | `groups` | The claim with the groups. Use `roles` for the app roles of Entra ID. |
| `admins` | none | The users that can log in as administrator, for example `alice@example.com` |
| `admin_groups` | none | The groups whose members can log in as administrator |
| `portal` | false | The users can log in to the user portal. The user must be the **Directory user** of an enabled extension. |

When `admins` and `admin_groups` are both empty, no user of the
identity provider is an administrator.

Issuer examples:

| Provider | Issuer |
| --- | --- |
| Microsoft Entra ID | `https://login.microsoftonline.com/<tenant-id>/v2.0` |
| Google Workspace | `https://accounts.google.com` (Google sends no groups: use `admins`) |
| Okta | `https://<company>.okta.com` |
| Keycloak | `https://<host>/realms/<realm>` |
| Authentik | `https://<host>/application/o/<slug>/` |

Notes:

- Use HTTPS for the GUI ([web.md](web.md), [certificates.md](certificates.md)).
- An email that the provider did not verify does not name a user.
- Entra ID sends the IDs of the groups, not the names. Add the
  "groups" claim to the token in the application settings.

## SCIM

1. Make a long random token, for example with
   `openssl rand -base64 32`.
2. Add `"scim"` to the `"web"` object and restart D-PBX:

```json
"scim": {
  "token": "<token>",
  "numbers": "200-899"
}
```

3. At the directory, add a SCIM application ("provisioning"). The
   tenant URL is the address of the GUI followed by `/scim/v2`, for
   example `https://pbx.example.com/scim/v2`. The secret token is the
   token of step 1.

| Key | Default | Meaning |
| --- | --- | --- |
| `token` | none | The bearer token of the directory. At least 20 characters. |
| `numbers` | `200-899` | The range of the numbers of new extensions |

How the directory and D-PBX agree:

| SCIM attribute | Extension |
| --- | --- |
| `userName` | **Directory user**. Single sign-on to the user portal uses it. |
| `displayName`, or `name` | **Name** |
| The work phone number (`phoneNumbers`, type `work`) | **Number**, if it has 2 to 8 digits. Otherwise a new user gets the next free number of `numbers`. |
| `active` | **Enabled** |
| `externalId` | The ID of the user in the directory |

- A new extension gets a random SIP password. Give the password to the
  phone of the user, or use provisioning ([provisioning.md](provisioning.md)).
- When the directory removes a user, D-PBX removes the extension. If the
  database must keep the extension (for example, a device line uses it),
  D-PBX disables it and clears its directory user.
- D-PBX applies each change at once, as for a change in the GUI.

**Warning.** The token gives control of the extensions. Keep it secret,
and use HTTPS.
