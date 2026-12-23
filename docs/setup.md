# Setup wizard

A new D-PBX installation starts with a setup wizard in the web GUI. The
wizard sets the administrator, the telephony cards, the database, the
directory and the first user. Then D-PBX starts with these settings.

## When the wizard starts

`dpbx -config FILE` starts the wizard in place of D-PBX when the file
has a `"web"` object with no `password_hash`. The default configuration
of the D-PBX distribution is such a file:

    {
      "web": { "addr": "0.0.0.0:80" }
    }

The wizard listens on the address of the web GUI (`addr` and
`network`).

## The setup code

Only a person with the setup code can use the wizard. D-PBX makes a new
code each time the wizard starts, for example `K7QF-2MXD`.

- The console of the machine shows the code on the status screen.
- The D-PBX log shows the code.
- The file `/run/dpbx/setup-code` holds the code. Only root can read it.

After 5 wrong codes from one address, the wizard refuses that address
for 10 minutes. The wizard has one session at a time: a correct code
ends the session before.

## The steps

![The hardware step](images/setup-hardware.png)

1. **Administrator.** The user name and the password (10 characters or
   more) of the super administrator. This user can change all the
   settings in the web GUI and on the console.
2. **Telephony cards.** The wizard runs `dahdi_scan` and shows each span
   of the DAHDI cards. For each E1, T1 or basic rate span, you can make
   it an ISDN line of D-PBX ([isdn.md](isdn.md)) on the user or the
   network side. Select the echo canceller: OSLEC, MG2 or none. A card
   with a hardware echo canceller (VPM or Octasic module) uses it in
   place of the software. "Download card firmware" runs `dahdi-fw-get`.
   With no cards, push Next.
3. **Database and directory.** The database of the web GUI: SQLite on
   this machine, PostgreSQL, MySQL, MariaDB or SQL Server
   ([store.md](store.md)). The wizard makes the folder `/var/lib/dpbx`. A
   SQLite file in another folder needs a folder that exists. The directory is optional
   ([ldap.md](ldap.md)). Each has a Test button.
4. **First user.** The extension, the name, the SIP password and an
   optional PIN of the first phone. The wizard makes a random SIP
   password. Clear "Add a user" to add no user.
5. **Finish.** The wizard shows the settings. Finish applies them.

Back goes to the step before and keeps the values.

## What Finish does

1. It makes the database tables and adds the first user.
2. With cards, it writes `echo_can` in `/etc/dahdi/genconf_parameters`,
   runs `dahdi_genconf system`, changes the `dchan` lines of
   `/etc/dahdi/system.conf` to `hardhdlc` for the ISDN lines, and runs
   `dahdi_cfg -vv`.
3. It writes `web`, `store`, `ldap` and `isdn` in the configuration
   file. The other objects of the file and their order stay as they
   are.

If a step fails, the wizard shows the error and you can try again. Then
D-PBX starts with the new configuration and the web GUI opens on the
same address. Log in as the administrator.

## Run the wizard again

Remove `password_hash` from the `"web"` object and restart D-PBX. The
wizard adds the first user only if the extension does not exist.
