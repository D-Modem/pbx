# Sandbox of the helper programs

D-PBX starts other programs for some work: ffmpeg, sox and ghostscript
for audio and faxes, flite and espeak for speech, whisper for speech
recognition, and the programs of modems and cluster hooks. These
programs read files from outside, for example a fax that a user
uploads. A bad file, or a program that runs too long, must not take the
CPU or the memory from the calls.

D-PBX runs each helper program in a sandbox:

- **Limits.** The program is in a cgroup of its profile, with a memory
  limit, a CPU limit and a limit of processes. All the programs of a
  profile share the limits.
- **No network.** The program has a network namespace with no network,
  unless its profile permits the network.
- **A private temporary folder.** `TMPDIR` is a new folder. D-PBX
  removes it when the program stops.
- **A process group.** The program stops when D-PBX stops.

The calls themselves stay in the D-PBX process. The modules pass the
audio in memory, so a container for each module would only add delay.

## Profiles

| Profile | Programs | Memory | CPU | Processes | Network |
| --- | --- | --- | --- | --- | --- |
| `media` | ffmpeg, sox and ghostscript: music on hold from files and programs, faxes, prompts, the speaking clock | 512 MiB | 100% | 64 | no |
| `stream` | ffmpeg for a music-on-hold `url`, and a music-on-hold `command` with `"network": true` ([moh.md](moh.md)) | 256 MiB | 50% | 32 | yes |
| `speech` | Text to speech (`tts`) | 256 MiB | 50% | 32 | no |
| `asr` | Speech recognition (`asr` with a command) | 2048 MiB | 200% | 64 | no |
| `script` | The programs of modem profiles (`exec`), the cluster hooks | 256 MiB | 50% | 64 | yes |
| `login` | dmodem-login for each modem call (`app.modem` with `sandbox=login`, [login-bbs.md](login-bbs.md)) | 256 MiB | 50% | 128 | yes |

The CPU limit is in percent of one CPU: 200% is two CPUs.

## Settings

The sandbox is on by default. The `"sandbox"` object of the
configuration file changes the limits of a profile, or turns the
sandbox off:

    "sandbox": {
      "profiles": {
        "asr": { "memory_mb": 4096, "cpu_percent": 400, "pids": 64 }
      }
    }

| Key | Meaning |
| --- | --- |
| `off` | true: the helpers run with no sandbox |
| `profiles` | The limits by profile. A profile that is not here keeps its default limits. A value of 0 is no limit. |
| `memory_mb` | The memory limit in MiB. The program has no swap. |
| `cpu_percent` | The CPU limit in percent of one CPU |
| `pids` | The limit of processes and threads |
| `network` | true: the program has the network |

## What the system must have

| Part | Needs | Without it |
| --- | --- | --- |
| Limits | cgroup v2, and the right to make cgroups under the cgroup of D-PBX (root, or a delegated cgroup) | No limits |
| No network | Root, or user namespaces for other users | The program has the network |
| Temporary folder, process group | Nothing | |

When D-PBX starts, the log tells which parts are on, and why a part is
off.

## The cgroups

D-PBX makes this tree under its own cgroup. It moves itself to `main`,
because a cgroup v2 with child cgroups cannot have processes:

    /sys/fs/cgroup/dpbx          the service (OpenRC)
    ├── main                     D-PBX and its supervisor
    └── helpers
        ├── media
        ├── stream
        ├── speech
        ├── asr
        ├── script
        └── login

If D-PBX is in the root cgroup, for example in a container, the
profiles go to `/sys/fs/cgroup/dpbx-helpers`.

## The service

`packaging/openrc/dpbx.initd` and `dpbx.confd` are the OpenRC service.
`/etc/conf.d/dpbx` gives the service its own cgroup:

| Setting | Value | Meaning |
| --- | --- | --- |
| `cpu.weight` | 1000 | The calls get the CPU before other programs (the default is 100). |
| `memory.low` | 256M | The kernel takes memory from D-PBX last. |
| `memory.high` | max | Set it to about 3/4 of the memory of the machine, so that the console and SSH stay usable. |

`rc_cgroup_cleanup="YES"` stops all the processes of the service, the
helpers included, when the service stops.
