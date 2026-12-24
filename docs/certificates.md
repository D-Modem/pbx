# TLS certificates (ACME)

D-PBX can get a free TLS certificate from Let's Encrypt, ZeroSSL or
another ACME authority (RFC 8555), and renew it before it ends. These
servers can use the certificate:

- The web GUI and the meeting page (`"web"`)
- The provisioning server (`"provision"`)
- The secure WebSocket sockets of browser phones (`"sip"` →
  `"websocket"`)

Browsers ask for a trusted certificate before they let a page use the
microphone and the camera. Thus WebRTC phones and the meeting page need
one.

## Example

```json
{
  "acme": {
    "names": ["pbx.example.net"],
    "email": "admin@example.net",
    "challenge": "dns",
    "dns_provider": "cf"
  },
  "dns": {"providers": {"cf": {"type": "cloudflare", "token": "<API token>"}}},
  "web": {"addr": "0.0.0.0:443", "acme": true},
  "provision": {"acme": true},
  "sip": {"websocket": [{"addr": "0.0.0.0:8089", "acme": true}]}
}
```

## The "acme" object

| Key | Default | Meaning |
| --- | --- | --- |
| `names` | none | The host names of the certificate. The first name is the subject. The names must point to D-PBX for the HTTP check. |
| `email` | none | The contact address of the account. The authority sends notices to it. |
| `directory` | `letsencrypt` | `letsencrypt`, `letsencrypt-staging`, `zerossl`, or the directory URL of a different authority |
| `eab_key_id`, `eab_hmac` | none | The external account binding. ZeroSSL and some other authorities give these for your account. |
| `challenge` | `http` | How D-PBX proves that it controls the names: `http` or `dns`. See below. |
| `http_addr` | `:80` | The listen address of the HTTP check |
| `dns_provider` | none | For the DNS check: the name of a provider in `"dns"` → `"providers"` ([dns.md](dns.md#dns-providers)) |
| `dns_wait` | 30 | For the DNS check: the seconds to wait after D-PBX sets the TXT record |
| `dir` | `acme` | The folder of the account key and the certificate |
| `renew_days` | 30 | D-PBX gets a new certificate this number of days before the end of the old one |

Use `letsencrypt-staging` for the first tests. Its certificates are not
trusted, but its limits are much higher. Then change to `letsencrypt`.

## The checks

**HTTP check (`http`).** The authority gets a file from
`http://<name>/.well-known/acme-challenge/` on port 80. D-PBX listens
on `http_addr` only while a check runs. Port 80 on the internet must
reach D-PBX. Behind NAT, forward TCP port 80 ([dns.md](dns.md#port-forwarding)).
On Linux, a port below 1024 needs the capability
`CAP_NET_BIND_SERVICE`.

**DNS check (`dns`).** D-PBX sets a TXT record at
`_acme-challenge.<name>` through the DNS provider, waits `dns_wait`
seconds, and removes the record after the check. No port must be open.
The provider must be able to set TXT records: `cloudflare`, `rfc2136` or
`duckdns`.

## Use the certificate

| Server | Setting | Without a certificate yet |
| --- | --- | --- |
| The web GUI | `"acme": true` in `"web"`. The GUI then serves HTTPS on `addr` and sets the Secure flag on its cookies. | The TLS connections fail |
| The provisioning server | `"acme": true` in `"provision"`. It replaces `cert` and `key`. | HTTPS uses a self-signed certificate |
| A WebSocket socket | `"acme": true` on the entry. The socket is then `wss`. | The TLS connections fail |

The web GUI can also serve HTTPS with its own files: `tls_cert` and
`tls_key` in `"web"`.

## Renewal

D-PBX looks at the certificate when it starts and then each 12 hours.
If the certificate ends in less than `renew_days`, D-PBX gets a new one.
The servers use the new certificate for new connections at once, with
no restart. If an order fails, the log shows the error, and D-PBX tries
again after 1 hour.

The folder `dir` has these files:

| File | Contents |
| --- | --- |
| `account.key` | The key of the account at the authority |
| `cert.pem` | The certificate chain, the certificate of D-PBX first |
| `key.pem` | The private key of the certificate |

Other programs on the machine can read `cert.pem` and `key.pem`. D-PBX
writes them with mode 600. If you change `names`, D-PBX gets a new
certificate at the next start.
