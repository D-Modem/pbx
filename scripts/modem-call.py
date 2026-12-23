#!/usr/bin/env python3
"""Make one modem call between two dmodemd modems through D-PBX.

The answering modem must be registered with D-PBX (dmodemd -L). The
calling modem dials the number of the answering modem. When the modems
connect, the script sends random data in the two directions and checks
it byte for byte.

Usage: modem-call.py CALLER_TTY ANSWER_TTY NUMBER [MODULATION [BYTES]]

ANSWER_TTY "-" calls an echo line: a modem of D-PBX answers (app.worker
and dmodem-dpbx with a profile that sends the data back). Then the data
goes from the caller to the echo line and back to the caller.

MODULATION is the argument of AT+MS, for example V34 or V90. An empty
string or "auto" lets the modems select. BYTES is the size of the data
in each direction (default 8192).
Exit status: 0 if the call connected and the data was correct.
"""

import os
import re
import select
import sys
import termios
import time
import tty


def open_tty(path):
    """Open a modem pty in raw mode and return its file descriptor.

    path: the device path, for example /dev/ttyDM1.
    """
    fd = os.open(path, os.O_RDWR | os.O_NOCTTY)
    tty.setraw(fd)
    attrs = termios.tcgetattr(fd)
    attrs[2] |= termios.CLOCAL
    termios.tcsetattr(fd, termios.TCSANOW, attrs)
    return fd


def read_until(fd, patterns, timeout):
    """Read from fd until a pattern matches. Return (match, text).

    fd: the modem file descriptor.
    patterns: regular expressions as bytes.
    timeout: seconds to wait.
    """
    buf = b""
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        r, _, _ = select.select([fd], [], [], 0.2)
        if r:
            buf += os.read(fd, 4096)
            for p in patterns:
                m = re.search(p, buf)
                if m:
                    return m, buf
    return None, buf


def command(fd, cmd, timeout=5):
    """Send an AT command and require OK.

    fd: the modem file descriptor.
    cmd: the command without the CR.
    timeout: seconds to wait for OK.
    """
    os.write(fd, cmd.encode() + b"\r")
    m, buf = read_until(fd, [rb"OK\r\n", rb"ERROR\r\n"], timeout)
    if not m or m.group(0).startswith(b"ERROR"):
        sys.exit(f"{cmd}: {buf!r}")


def transfer(src, dst, size, timeout):
    """Send size random bytes from src to dst and check them.

    The modems use V.42 error correction, so the data must arrive with
    no errors. Return the throughput in bit/s.
    """
    data = os.urandom(size)
    got = b""
    sent = 0
    start = time.monotonic()
    end = start + timeout
    while len(got) < size and time.monotonic() < end:
        w = [src] if sent < size else []
        r, w, _ = select.select([dst], w, [], 0.2)
        if w:
            sent += os.write(src, data[sent:sent + 256])
        if r:
            got += os.read(dst, 4096)
    if got[:size] != data:
        sys.exit(f"data error: sent {size} bytes, got {len(got)} "
                 f"(first difference at {next((i for i, (a, b) in enumerate(zip(data, got)) if a != b), len(got))})")
    return size * 8 / (time.monotonic() - start)


def main():
    """Run the call and print the result."""
    if len(sys.argv) < 4:
        sys.exit(__doc__)
    caller = open_tty(sys.argv[1])
    answer = None if sys.argv[2] == "-" else open_tty(sys.argv[2])
    number = sys.argv[3]
    modulation = sys.argv[4] if len(sys.argv) > 4 and sys.argv[4] != "auto" else ""
    size = int(sys.argv[5]) if len(sys.argv) > 5 else 8192

    for fd in (caller, answer):
        if fd is None:
            continue
        command(fd, "ATZ")
        command(fd, "ATE0")
        if modulation:
            command(fd, f"AT+MS={modulation}")
    if answer is not None:
        command(answer, "ATS0=1")   # answer on the first ring
    command(caller, "ATX3")     # SIP has no dial tone

    os.write(caller, f"ATDT{number}\r".encode())
    patterns = [rb"CONNECT[^\r]*\r\n", rb"NO CARRIER", rb"BUSY", rb"NO ANSWER", rb"ERROR"]
    m, buf = read_until(caller, patterns, 90)
    if not m or not m.group(0).startswith(b"CONNECT"):
        sys.exit(f"caller: no connection: {buf!r}")
    if answer is None:
        # The echo line sends each byte back: the round trip.
        print("caller:", m.group(0).decode().strip(), "| echo line")
        rate = transfer(caller, caller, size, 240)
        print(f"data correct: caller to echo line and back {rate:.0f} bit/s")
    else:
        m2, buf2 = read_until(answer, [rb"CONNECT[^\r]*\r\n"], 10)
        if not m2:
            sys.exit(f"answerer: no CONNECT: {buf2!r}")
        print("caller:", m.group(0).decode().strip(), "| answerer:", m2.group(0).decode().strip())
        up = transfer(caller, answer, size, 120)
        down = transfer(answer, caller, size, 120)
        print(f"data correct: caller to answerer {up:.0f} bit/s, answerer to caller {down:.0f} bit/s")

    time.sleep(1)
    os.write(caller, b"+++")
    time.sleep(1.5)
    os.write(caller, b"ATH\r")
    read_until(caller, [rb"OK"], 10)


if __name__ == "__main__":
    main()
