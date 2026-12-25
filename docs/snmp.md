# SNMP

D-PBX has an SNMP agent. A network monitor (NMS) can read the status
light, the alarm counts and the active alarms. D-PBX can also send a
trap for each alarm.

The agent is read-only. It uses SNMP v2c for requests. Traps use SNMP
v2c or SNMP v3.

## Turn it on

Add the `snmp` object to the configuration file:

```json
"snmp": {
  "listen": "0.0.0.0:161",
  "community": "a-long-secret",
  "allow": ["10.0.0.0/8"],
  "contact": "noc@example.net",
  "location": "Rack 4, Main St POP",
  "traps": [
    {"addr": "nms.example.net", "community": "traps", "min_severity": "major"},
    {"addr": "10.1.1.5:162", "version": "3", "user": "dpbx",
     "auth": "SHA256", "auth_password": "auth-secret",
     "priv": "AES", "priv_password": "priv-secret"}
  ]
}
```

| Key | Default | Description |
| --- | --- | --- |
| `listen` | `127.0.0.1:161` | The UDP address of the agent. |
| `community` | empty | The v2c community. A request with a different community gets no answer. If it is empty, the agent answers no request and only sends traps. |
| `allow` | private networks | The addresses that can send requests. Other addresses get no answer. |
| `contact`, `location` | empty | The values of sysContact and sysLocation. |
| `enterprise` | `32473` | Your IANA private enterprise number. Refer to [The enterprise number](#the-enterprise-number). |
| `traps` | none | The trap receivers. |

Each trap receiver has these keys:

| Key | Default | Description |
| --- | --- | --- |
| `addr` | (required) | The host of the receiver. The default port is 162. |
| `version` | `2c` | `2c` or `3`. |
| `community` | `public` | The v2c community. |
| `user` | (required for v3) | The v3 user name. |
| `auth`, `auth_password` | `SHA256` | The v3 authentication: `SHA`, `SHA256` or `SHA512`. The password has 8 characters or more. |
| `priv`, `priv_password` | `AES` | The v3 privacy: `AES`, `AES256` or `none`. |
| `min_severity` | `minor` | The lowest severity that sends a trap. A clear sends a trap when the alarm sent one. |

## What you can read

Load the MIB file [D-PBX-MIB.txt](mibs/D-PBX-MIB.txt) in your NMS. It
also needs ITU-ALARM-TC-MIB (RFC 3877).

The objects are under `1.3.6.1.4.1.<enterprise>.1.1`:

| Object | OID | Value |
| --- | --- | --- |
| dpbxStatus | `.1.0` | The status light. 1 normal, 3 critical, 4 major, 5 minor, 6 warning. |
| dpbxStatusText | `.2.0` | Normal, Critical, Major, Minor or Warning. |
| dpbxAlarmsCritical to dpbxAlarmsWarning | `.3.0` to `.6.0` | The number of active alarms at each level. |
| dpbxAlarmTable | `.7` | One row for each active alarm: severity, source, object, text, time raised and acknowledged. |

The agent also answers the system group: sysDescr, sysObjectID,
sysUpTime, sysContact, sysName and sysLocation.

Examples:

```sh
snmpget -v2c -c a-long-secret pbx1 1.3.6.1.4.1.32473.1.1.2.0
snmpwalk -v2c -c a-long-secret -m +D-PBX-MIB pbx1 dpbxAlarmTable
```

## Traps

D-PBX sends a trap when an alarm is raised, when it changes and when it
clears. Each trap has sysUpTime, snmpTrapOID and these objects of the
alarm: severity, source, object and text. A clear trap has severity 1.

A trap is not acknowledged. If the receiver is down, the trap is lost.
The alarm stays on the Alarms page and in the status log.

## The enterprise number

The default enterprise number 32473 is for documentation (RFC 5612).
It works, but other products can use it too. Get a free private
enterprise number from IANA at <https://pen.iana.org/>. Then set it in
`enterprise` and change `enterprises 32473` in the MIB file.

## Security

- SNMP v2c sends the community as clear text. Use it only on a
  management network, and set `allow`.
- The agent cannot change settings. A SET request gets the error
  notWritable.
- Use SNMP v3 with privacy for traps that go over a network that you do
  not trust.
