# Directory users (LDAP)

D-PBX can read its users from an LDAP directory, for example Active
Directory, OpenLDAP, 389 Directory Server or FreeIPA. Each user with a
phone number becomes an extension:

- The name goes to the phonebook.
- The email address goes to the voicemail box of the extension. Thus
  voicemail to email and the personal fax machine
  ([fax.md](fax.md#a-personal-fax-machine-for-each-user)) send to that
  address.
- A SIP password from the directory, if it has one, goes to the device
  of the extension.

The members of an admin group can log in to the web GUI and to the
console ([console.md](console.md)) with their directory password.

## Settings

You can set the directory on the console of the machine
([console.md](console.md#the-directory-form)), or in the configuration
file:

    "ldap": {
      "url": "ldaps://dc1.example.com",
      "bind_dn": "CN=dpbx,OU=Service Accounts,DC=example,DC=com",
      "bind_password": "secret",
      "base_dn": "OU=Staff,DC=example,DC=com",
      "filter": "(&(objectClass=user)(!(userAccountControl:1.2.840.113556.1.4.803:=2)))",
      "login_attribute": "sAMAccountName",
      "number_attribute": "ipPhone",
      "extension_digits": 4,
      "admin_group": "CN=PBX Admins,OU=Groups,DC=example,DC=com",
      "voicemail": true
    }

| Setting | Default | Meaning |
| --- | --- | --- |
| `url` | | `ldap://host`, `ldaps://host` or with a port |
| `starttls` | false | Start TLS on an `ldap://` connection |
| `ca` | the system CAs | A PEM file of the CA of the server |
| `bind_dn`, `bind_password` | anonymous | The service account that reads the users. Give it read access only. |
| `base_dn` | | Where the search for users starts |
| `filter` | `(objectClass=person)` | The users to read. The Active Directory example above leaves out the disabled accounts. |
| `login_attribute` | `uid` | The log-in name. Active Directory: `sAMAccountName` |
| `number_attribute` | `telephoneNumber` | The phone number. Active Directory often uses `ipPhone`. |
| `extension_digits` | 0 | Use the last digits of the number as the extension. 0 uses all the digits. `+1 555 123 4567` with 4 is extension `4567`. |
| `name_attribute` | `displayName` | The name. With no value, `cn` |
| `email_attribute` | `mail` | The email address |
| `sip_secret_attribute` | none | The attribute with the SIP password of the device. With none, the SIP password comes from the file or the store. |
| `admin_group` | none | The DN of the group whose members can log in to the web GUI and the console. With none, no directory user can log in. |
| `voicemail` | false | Give each user with an email address a voicemail box. A box of the file keeps its settings and gets only the address, if it has none. |
| `refresh` | 15 | The minutes between two reads of the directory |
| `timeout` | 10 | The time limit of one request, in seconds |

## SIP passwords

A phone logs in to SIP with a digest of its password. LDAP cannot check
a digest, because it checks only the password itself. Thus D-PBX needs
the SIP password of each device:

- Keep the SIP passwords in the store or the file, as for other
  extensions. The directory then gives the name, the email and the
  log-in. This is the usual setup. Automatic provisioning
  ([provisioning.md](provisioning.md)) puts the passwords on the phones.
- Or keep them in an attribute of the directory, and set
  `sip_secret_attribute`. Only the service account must be able to read
  that attribute. Use a separate attribute, not the password of the
  user.

A user of the directory replaces a SIP user of the file or the store
with the same number.

## How the log-in works

1. D-PBX searches for the log-in name as the service account.
2. It checks that the entry is in the admin group: the group has the
   entry in `member` or `uniqueMember`, or the log-in name in
   `memberUid`.
3. It binds as the entry with the password. The password policy of the
   server applies, for example a lock-out after failed log-ins.

An empty password is refused, because LDAP takes a bind with no
password as an anonymous bind. The administrator of `web.user` can
always log in with `web.password_hash`, also when the directory server
is down.

## When the directory server is down

D-PBX keeps the users of the last good read. The phones of the
directory users keep working, and D-PBX tries again at the next
refresh. A directory log-in fails until the server is back.
