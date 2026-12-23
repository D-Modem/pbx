# Backup and restore

A backup of D-PBX is one `.tar.gz` file. It has:

- The configuration file.
- All rows of the D-PBX tables in the database: extensions, trunks,
  routes, user features, devices, call records and clients.
- The spool files: voicemail, call recordings, faxes to send, wake-up
  calls and hot-desk log-ins. By default, this is all of
  `/var/spool/dpbx`.

The database rows have the same form for all databases. Thus, you can
restore a backup of SQLite into PostgreSQL, MariaDB, MySQL or SQL
Server, for example when you move to a larger server.

The backup has the SIP passwords, the PINs and the secrets of the
time-based PINs. D-PBX writes it with mode 0600. Keep it where only the
administrator can read it.

## Make a backup

    dpbx -config /etc/dpbx/dpbx.json -backup /root/dpbx-backup.tar.gz

D-PBX can run while you make a backup. Use `-backup -` to write the
backup to standard output, for example to send it to another host:

    dpbx -config /etc/dpbx/dpbx.json -backup - | ssh backup-host 'cat > dpbx.tar.gz'

## Automatic backups

D-PBX can make a backup at an interval while it runs:

    "backup": {
      "dir": "/var/backups/dpbx",
      "every": 24,
      "keep": 7,
      "exclude": ["/var/spool/dpbx/recordings"]
    }

| Setting | Default | Description |
| --- | --- | --- |
| `dir` | none | The folder of the automatic backups. Without it, D-PBX makes no automatic backups. |
| `every` | 24 | The hours between two backups. The first backup is one interval after D-PBX starts. |
| `keep` | 7 | The number of backups to keep. D-PBX removes the oldest backups after a new one. |
| `paths` | `["/var/spool/dpbx"]` | The folders and files of each backup, also for `-backup` |
| `exclude` | none | Folders or files in `paths` to leave out, for example the call recordings, which can be large |

The names of the files are `dpbx-YYYYMMDD-HHMMSS.tar.gz`, in UTC. Each
backup and each failure is in the log. Copy the backups to a different
machine: a backup on the same disk does not help when the disk fails.

## Restore a backup

1. Install D-PBX on the new machine.
2. Stop D-PBX if it runs.
3. Restore the backup:

        dpbx -config /etc/dpbx/dpbx.json -restore /root/dpbx-backup.tar.gz

4. Start D-PBX.

The restore does these steps:

1. If the configuration file does not exist, the restore writes the
   file of the backup to the `-config` path. If the file exists, it
   stays, and the restore uses it. Thus, you can change the database
   in the configuration file before the restore, to move to a
   different database.
2. The restore makes the D-PBX tables (as `-migrate`) and adds the rows
   of the backup, with the same IDs. All rows go in one transaction: if
   a row fails, the database does not change.
3. The restore writes the spool files to their paths. A file that
   exists stays.

| Option | Description |
| --- | --- |
| `-replace` | Delete the rows that the D-PBX tables have before the restore. Without it, a database with rows is an error. |
| `-overwrite` | Replace the configuration file and the spool files that exist |

The restore writes spool files only in the `paths` of the
configuration. A backup from a newer D-PBX, with a newer database
schema, does not restore into an older D-PBX: update D-PBX first.

## Limits

- The `users` table of the BBS is not in the backup. The BBS keeps its
  own backup. Restore the BBS before D-PBX if you use the clients
  pages.
- The prompts and music on hold are not in the backup by default. Add
  their folders to `paths`, or install them again with
  `-fetch-prompts`.
- Files that change while the backup runs can be in their old or new
  form. The database rows come from one read of each table.
