# Device provisioning

D-PBX makes the configuration files of phones, ATAs and gateways from
its database. A device gets its file from D-PBX when it starts. Then
it registers its lines with no manual setup.

This page gives the configuration, the Devices page, the profile format
and the security rules.

## How a device gets its file

1. The device starts and gets a DHCP lease. The DHCP server gives the
   address of D-PBX in option 66 (most phones) or option 150 (Cisco).
2. The device asks D-PBX for its file. The file name has its MAC
   address, for example `cfg000b82123456.xml`.
3. D-PBX finds the device in the `pbx_devices` table, makes the file
   from the profile templates and sends it.
4. The device applies the file and registers each line.

D-PBX does not run a DHCP server. Set the option on your DHCP server.
Use the URL with the token of the device:

    option 66: https://10.20.0.1:8443/p/<token>

## Configuration

Add a `"provision"` object to the configuration file. It needs a
`"store"`.

    "networks": {
      "mgmt":  {"role": "management", "interface": "eth0.10", "vlan": 10},
      "voice": {"role": "voice", "interface": "eth0.20", "vlan": 20},
      "wan":   {"role": "internet", "interface": "eth1", "public": "203.0.113.7"}
    },
    "provision": {
      "network": "voice",
      "allow": ["10.20.0.0/24"]
    }

| Key | Default | Description |
| --- | --- | --- |
| `network` | the first `voice` network; all addresses if there are no networks | The network that the file servers listen on. The devices get the SIP address of this network. |
| `http_port` | `8088` | The HTTP port. |
| `https_port` | `8443` | The HTTPS port. |
| `tftp_port` | `0` (no TFTP) | The TFTP port. Devices use `69`. On Linux, port 69 needs `CAP_NET_BIND_SERVICE`. |
| `ssh` | none | The SSH client of the `ssh-push` method (Cisco IOS). Refer to [Cisco IOS gateways](#cisco-ios-gateways). |
| `cert`, `key` | a self-signed certificate | PEM files of the HTTPS certificate. |
| `acme` | false | Use the certificate of `"acme"` for HTTPS, in place of `cert` and `key` ([certificates.md](certificates.md)). Until D-PBX has it, HTTPS uses a self-signed certificate. |
| `min_tls` | `1.2` | The lowest TLS version: `1.2` or `1.3`. A device that has only TLS 1.0 or 1.1 must use HTTP. |
| `allow` | the private address ranges | The source addresses or prefixes that can get files. |
| `profiles` | none | A folder with more profiles. A profile there replaces a built-in profile with the same name. |
| `sip_host` | the address of `network` | The SIP server address for the devices. |
| `sip_port` | `5060` | The SIP port for the devices. |
| `ntp` | none | The time server for the devices. |

If you set `http_port` or `https_port`, set the two keys. A port of `0`
stops that server.

### Networks

The `"networks"` object gives the networks (usually VLANs) of D-PBX by
name. Each network has a role:

| Role | Use |
| --- | --- |
| `management` | The web GUI, SSH to devices, the web pages of the devices |
| `voice` | SIP and RTP of phones and ATAs, the provisioning servers |
| `internet` | SIP trunks |

| Key | Description |
| --- | --- |
| `role` | `management`, `voice` or `internet` |
| `interface` | The interface, for example `eth0.20`. D-PBX uses its first IPv4 address. |
| `address` | The local IP address. Set `interface` or `address`, not the two. |
| `vlan` | The 802.1Q tag that the device templates use. `0` is untagged. D-PBX does not tag frames. |
| `public` | The address for Contact and SDP behind NAT. |

The operating system makes the VLAN interfaces, for example with
systemd-networkd or netplan. D-PBX only binds to their addresses.

## Devices page

![The devices page](images/gui-devices.png)

The Devices page of the web GUI is there when the configuration has a
`"provision"` object.

1. Start the device. If D-PBX does not know it, it shows the device in
   "Unknown devices", with the file that it asked for.
2. Select the profile and click **Adopt**. You can also click
   **Add a device** and type the MAC address.
3. Click **Add**. D-PBX makes a random token and a random admin
   password. Click **Show the password** to see it.
4. Set an extension for each line, or type a first number and click
   **Make extensions for the empty lines**. Each new extension gets a
   random SIP password.
5. Set the settings of the profile. An empty setting uses the default
   (the grey text). Put other settings in **Other settings**, one
   `KEY=VALUE` on each line.
6. Put the provisioning URL in DHCP option 66, or in the device.

A line setting that is part of a file name (for example the IPEI of a
DECT handset) must be set. Without it, the line gets no file.

| Button | Function |
| --- | --- |
| A file name | Shows the file with the passwords masked |
| **With passwords**, **Download** | Shows or saves the file as the device gets it |
| **Resync now** | Starts the resync method of the profile. The page shows the result. `sip-notify` (for example the Grandstream DP75x) sends a SIP NOTIFY with the event of the profile (default `check-sync`) to the SIP user of each line, until one line answers. Thus, at least one line must be registered. `ssh-push` (Cisco gateways) sends the configuration over SSH. |
| **Change the token** | Gives the device a new token. The old URL stops at once: set the new URL in the device. |

## Branch survival

A phone at a branch office can have a backup server: the branch node
of its site ([cluster.md](cluster.md#branch-survival)). Set these
device settings in **Other settings**:

| Setting | Meaning |
| --- | --- |
| `backup_server` | The address of the branch node |
| `backup_port` | The SIP port of the branch node; default the SIP port of D-PBX |

The Poly VVX profile writes `reg.N.server.2`. The Yealink profiles
write `account.N.sip_server.2` and successive registration, so that the
phone uses server 2 only when server 1 does not answer. The other
profiles do not use these settings yet.

## Cisco IOS gateways

A Cisco IOS gateway (for example the VG204) gets its configuration in
two stages, so that no SIP password goes over TFTP:

1. IOS autoinstall asks for `network-confg` and `router-confg` over
   TFTP. D-PBX finds the device by its source address. This file sets
   only the host name, SSH, and a local user with the hash of its
   password (`secret 5`).
2. One minute later, D-PBX connects over SSH from the management
   network and sends the voice configuration in configuration mode.
   Then it saves the configuration (`write memory`). If the gateway is
   not ready, D-PBX tries again each minute, 5 times.

IOS autoinstall does not send the MAC address. Thus, set the address of
the gateway in the device row (a DHCP reservation), or set the
`mgmt_ip` setting for the SSH connection.

    "provision": {
      "network": "voice",
      "tftp_port": 69,
      "ssh": {"network": "mgmt", "timeout": 120}
    }

| `ssh` key | Default | Description |
| --- | --- | --- |
| `network` | the first `management` network | The network of the SSH connections |
| `timeout` | `120` | The time for one push, in seconds |

### The first SSH password

The local user of stage 1 gets the admin password of the device. When
you add a device with no admin password, D-PBX makes a random password
of 26 characters. The device setting `first_secret` selects how stage 1
sends the password:

| `first_secret` | Stage 1 sends | Risk |
| --- | --- | --- |
| `hash` (default) | The MD5 hash of the admin password (`secret 5`) | A person on the network can read the hash. With a random password of 26 characters, it is not possible to find the password from the hash. |
| `once` | A one-time password as plain text (`secret 0`). Stage 2 replaces it with the admin password. | A person on the network can read the one-time password and log in before stage 2 replaces it (about one minute). |

The VG20x gateways have IOS 15.1. Stronger hashes (`secret 8` and
`secret 9`) start at IOS 15.3(3). Thus, use `hash` unless your
network has a person that you do not trust. Set a long admin password
if you set it yourself.

D-PBX keeps the SSH host key fingerprint of the first connection in the
device setting `ssh.hostkey`. After that, a different key stops the
push. If you replace the gateway, clear that setting.

The voice configuration gives each FXS port its extension number with
`credentials number`, G.711 with no VAD, and fax and modem
pass-through in G.711. A port with `modem_safe` also gets no echo
canceller and a fixed playout delay of 60 ms.

## URLs and the token

Each device has a token, a random secret in `pbx_devices.prov_token`.
When you add a device with no token, D-PBX makes a random token.
A device can send it in two ways:

- In the path: `https://10.20.0.1:8443/p/<token>/cfg000b82123456.xml`
- As the password of HTTP basic authentication, for devices that cannot
  put a token in the path: `https://10.20.0.1:8443/cfg000b82123456.xml`

TFTP has no token. Thus, a file with SIP passwords does not go over
TFTP, unless `pbx_devices.tftp_secrets` is true for the device.

## TFTP

The TFTP server is read-only (RFC 1350). It has the options `blksize`
(RFC 2348, up to 1428 bytes), `timeout` and `tsize` (RFC 2349). It
sends each block again after the timeout (default 1 second), 5 times.
A write request gets an error.

## Security rules

1. Only addresses in `allow` get files.
2. Only a known, enabled device gets a file. The token must be correct.
3. Each failure gets the same answer, `404 Not Found`. A scan thus
   cannot find which MAC addresses are known.
4. After 20 failures in 10 minutes, D-PBX bans the address for 1 hour.
5. An unknown MAC address goes into `pbx_device_pending`, so that the
   sysop can adopt the device.
6. A file with SIP passwords does not go over TFTP (refer to the token
   section).

## Profiles

Each device model is a profile: a folder with a `profile.json` file and
Go `text/template` files (`*.tmpl`). To add a device, add a folder. You
do not write Go code.

A profile can extend a parent profile with `"extends"`. It then gets the
manifest values and the templates of the parent. It replaces only the
values that it sets and the template blocks that it defines. A family
profile has `"abstract": true`; no device can use it.

### profile.json

| Key | Description |
| --- | --- |
| `extends` | The parent profile |
| `abstract` | `true` for a family profile |
| `vendor`, `models` | The vendor and the model names |
| `oui` | The first 6 hex digits (lower case) of the MAC addresses of the vendor. When the file names of two profiles match the request of an unknown device, the Devices page shows the profile with that OUI. |
| `status` | `tested` or `untested` |
| `class` | `voice` (default) or `network` |
| `lines` | `kind` (`fxs`, `handset`, `account` or `key`), `count`, and `settings`: the setting keys of each line |
| `identify` | How D-PBX finds the device of a request: `path-mac`, `source-ip` (the address of the last fetch, or the address that the sysop set) |
| `transports` | `https`, `http`, `tftp` |
| `files` | The files (refer to the next table) |
| `resync` | `method` (`sip-notify`, `ssh-push`, `http-get` or `none`) and `event` |
| `settings` | The settings of the device: `key`, `label` and `default` |

Each entry of `files`:

| Key | Description |
| --- | --- |
| `path` | The file name that the device asks for. Placeholders: `{mac}` (12 lower-case hex digits), `{MAC}` (upper case), `{line.KEY}` (a line setting) |
| `template` | The template file |
| `each` | `line` for one file for each line |
| `secrets` | `true` if the file has SIP passwords |
| `identify` | Replaces the `identify` of the profile for this file |
| `deliver` | `ssh-push` if D-PBX sends the file to the device. Such a file is never served. |
| `then` | `resync` to start the resync method after D-PBX sends the file |

### Template data

| Field | Content |
| --- | --- |
| `.MAC` | The MAC address, 12 lower-case hex digits |
| `.Device` | The device row: `Name`, `AdminUser`, `AdminSecret` and the other fields |
| `.Model` | The model |
| `.Lines` | Each line: `Port`, `Number`, `Name`, `User`, `Secret`, `ModemSafe`, `ModemOnHold`, `Hotline`, `HotlineDelay`, `Codecs`, `Settings` |
| `.Line` | The line of a file with `"each": "line"` |
| `.Server` | `SIPHost`, `SIPPort`, `Transport`, `ProvScheme`, `ProvHost`, `ProvPath`, `VoiceVLAN`, `MgmtVLAN`, `NTP` |
| `.Settings` | The profile defaults, with the device settings on top |
| `.Raw` | The device settings whose key starts with `raw.`, with no prefix |

A line with `ModemSafe` gets only the codecs `PCMU` and `PCMA`. Its
template must also turn off silence suppression and the echo canceller,
and set a fixed jitter buffer, if the device has these settings.

`ModemOnHold` is true for a line with `ModemSafe` and the line setting
`modem_on_hold` set to `yes`. The template must then turn on call
waiting with the caller ID of the waiting call. Without it, the
template must turn off call waiting, because the call waiting tone
stops a modem. Refer to [modem-on-hold.md](modem-on-hold.md).

A line without `ModemSafe` gets the caller ID of a waiting call, if the
device has this setting. D-PBX makes the line busy when the user turns
call waiting off. Refer to
[features.md](features.md#caller-id-on-call-waiting).

`Hotline` and `HotlineDelay` come from the line settings `hotline` and
`hotline_delay`. `Hotline` is empty if the setting has a character
that is not `0`-`9`, `*`, `#` or `+`. Refer to
[features.md](features.md#hotline-and-warm-line).

Use `.Raw` to let the sysop set a vendor parameter that the template
does not know. For example, the device setting `raw.P30` writes
`<P30>` in a Grandstream file.

Template functions:

| Function | Example | Result |
| --- | --- | --- |
| `add` | `{{add 4060 .Port -1}}` | `4060` for port 1 |
| `mac` | `{{mac "colon" .MAC}}` | `00:0b:82:12:34:56`; also `dash`, `dot`, `upper`, `plain` |
| `xml` | `{{xml .Name}}` | The text with XML escapes |
| `ios` | `{{ios .Name}}` | One word of a Cisco IOS command, in quotes if it has a space; a line break or `?` stops the template |
| `iosText` | `{{iosText .Name}}` | The text at the end of an IOS command, such as `description` |
| `type5` | `{{type5 .Device.AdminSecret .Device.Token}}` | The Cisco `secret 5` hash of a password |
| `once` | `{{once .Device.Token}}` | The one-time password of the `once` mode; masked in a preview |
| `upper`, `lower` | `{{upper .MAC}}` | The text in upper or lower case |
| `default` | `{{default "UTC" .Settings.tz}}` | The value, or the default if it is empty |
| `line` | `{{line .Name}}` | The text with control characters as spaces, for files with one `key = value` on each line |
| `list` | `{{template "gs-account" (list . 271 47)}}` | A list of the values, to give more than one value to a template |

## Built-in profiles

| Profile | Models | Status | Notes |
| --- | --- | --- | --- |
| `grandstream-base` | (family) | | The `gs_provision` XML frame, the provisioning server, and the `raw.` settings |
| `grandstream-dp75x` | DP752, DP750 | untested | Account N on handset N, all accounts on SIP profile 1. One file for each handset, `ipei_<IPEI>.xml`. |
| `cisco-ios` | (family) | | Stage 1 over TFTP, stage 2 over SSH. The setting `port_slot` gives the slot of the voice ports. |
| `cisco-vg204` | VG204 | untested | 4 FXS ports, `0/0` to `0/3` |
| `grandstream-gxp` | GXP2130, GXP2135, GXP2140, GXP2160, GXP2170, GRP2614, GRP2615, GRP2616 | untested | Accounts 1 to 4 |
| `grandstream-ht80x` | HT801, HT802 | untested | FXS 1 and 2. The data-line settings of FXS 2 are not set: use `raw.` settings. |
| `yealink-base` | (family) | | The `{mac}.cfg` file: one `key = value` on each line, and the `raw.` settings |
| `yealink-t4x` | T43U, T46U, T48U, T53W, T54W, T57W | untested | Accounts 1 to 12. The T43U has 12 accounts; the other models have more. |
| `polycom-vvx` | VVX 150, VVX 250, VVX 350, VVX 450 | untested | The master file `{mac}.cfg` names the phone file `phone{mac}.cfg`. A data line sets G.711 for all lines. |
| `cisco-spa-ata` | SPA112, SPA122, ATA191, ATA192 | untested | FXS 1 and 2. Set the Profile Rule of a new ATA one time: `https://<server>:8443/p/<token>/spa$MA.xml`. |
| `cisco-79xx-sccp` | 7940, 7960, 7941, 7961, 7942, 7962, 7945, 7965, 7970, 7971, 7975 | untested | The SCCP firmware: `SEP<MAC>.cnf.xml` over TFTP gives the address of `channel.sccp`. The lines are in the `sccp` object ([sccp.md](sccp.md)). The setting `load` selects a firmware image. |

The keys of the Yealink, Poly, Cisco SPA and Grandstream GXP and HT80x
profiles come from the administrator guides and configuration
templates of the vendors. No device of these profiles was tested yet.
If a device does not accept a value, set the correct value as a `raw.`
device setting, and tell us the result.

The P-values of the DP75x come from the BroadWorks partner
configuration guide for the Grandstream DP7XX, firmware 1.0.9.1. The
handset file format comes from the DP7xx release notes, firmware
1.0.15.6.

## Tests

The tests of `provision` render each profile and compare the result
with a file in `service/provision/testdata`. After a change to a template, run
`go test ./service/provision -update` and examine the difference.
