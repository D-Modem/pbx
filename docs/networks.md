# Networks and VLANs

D-PBX can use more than one network card and more than one VLAN. A
usual site has three networks:

| Network | Role | What uses it |
| --- | --- | --- |
| Management | `management` | The web GUI, SSH to devices, the web pages of the devices |
| Voice | `voice` | SIP and RTP of phones and ATAs, device provisioning |
| Internet | `internet` | SIP trunks |

Each server of D-PBX binds to the address of its network. Thus, a
phone on the voice VLAN cannot open the GUI, and the internet cannot
send REGISTER to D-PBX.

## Configuration

### 1. Give the networks

The `"networks"` object gives each network a name and a role. See
[provisioning.md](provisioning.md#networks) for all the keys.

    "networks": {
      "mgmt":  {"role": "management", "interface": "eth0.10", "vlan": 10},
      "voice": {"role": "voice", "interface": "eth0.20", "vlan": 20},
      "wan":   {"role": "internet", "interface": "eth1", "public": "203.0.113.7"}
    }

The operating system makes the VLAN interfaces, for example with
systemd-networkd or netplan. D-PBX does not tag frames. It only binds
to the addresses of the interfaces.

### 2. Open a SIP socket on each network

Add a `"listen"` list to `"sip"`. Each entry opens one UDP socket on
the address of a network.

    "sip": {
      "addr": "0.0.0.0:5060",
      "listen": [
        {"network": "voice"},
        {"network": "wan", "no_register": true}
      ]
    }

| Key | Default | Description |
| --- | --- | --- |
| `network` | none | The network name from `"networks"` |
| `port` | the port of `addr` | The UDP port |
| `no_register` | false | Refuse REGISTER and SUBSCRIBE with 403. Set it on the internet network, where only trunks connect. |

When `"listen"` has entries, D-PBX does not listen on `addr`. It uses
only the port of `addr`. The `host` key of `"sip"` has no effect: each
socket puts the `public` address of its network in Contact and in the
SDP. If the network has no `public` address, it puts the local address.
With `"public": "auto"`, the socket uses the public address that D-PBX
finds, and changes it when the address changes ([dns.md](dns.md)).

### 3. Put each trunk on a network

Set `network` on each trunk, usually to the internet network. The
trunk sends REGISTER and INVITE from the socket of that network.

    "trunks": {
      "pstn": {"host": "sip.example.net", "register": true, "network": "wan"}
    }

Without `network`, a trunk uses the first entry of `"listen"`. A
`network` that has no `"listen"` entry is an error.

### 4. Put the GUI on the management network

Set `network` in `"web"`. D-PBX puts the address of the network in
`addr` and keeps the port of `addr`.

    "web": {"network": "mgmt", "addr": ":8080"}

### 5. Put provisioning on the voice network

Set `network` in `"provision"`. See [provisioning.md](provisioning.md).

## How calls use the networks

- A phone registers on one socket. D-PBX records the network of the
  registration. Calls, message waiting NOTIFYs and other requests to
  the phone go out on the same socket.
- The RTP socket of a call binds to the address of the network of the
  call. The SDP gives the `public` address of that network, or the
  local address.
- A call between a phone and a trunk has two legs. Each leg uses its
  own network. D-PBX bridges the audio between the two networks.

[examples/dpbx-networks.json](../examples/dpbx-networks.json) is a full
example.
