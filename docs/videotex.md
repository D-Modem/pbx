# Videotex

Videotex terminals, for example the French Minitel, the British Prestel
sets and the German BTX terminals, use a V.23 modem: 1200 bit/s from
the server to the terminal, and 75 bit/s from the terminal to the
server. D-PBX answers such a call with the Go modem of `app.modem`, and
connects the terminal to a videotex server over TCP or WebSocket.

Thus a Minitel on an analog telephone adapter (ATA) can reach the
videotex services of today, or a videotex BBS on your network.

## Routes

    "routes": {
      "3615": {
        "app": "app.modem",
        "args": ["modulation=V23", "parity=even", "ws=wss://videotex.example.org/ws"]
      },
      "3614": {
        "app": "app.modem",
        "args": ["modulation=V23", "parity=even", "tcp=10.0.0.20:3614"]
      }
    }

On the Minitel, dial the number, wait for the high tone, and push
"Connexion/Fin". The page of the server comes on the screen.

| Setting | Value for videotex |
| --- | --- |
| `modulation` | `V23`: D-PBX answers at 1200/75 bit/s |
| `parity` | `even` for a Minitel. A Minitel sends 7 data bits and an even parity bit. D-PBX removes the parity bit from the data of the terminal, and adds it to the data of the server. Use the parity that the terminal and the server use. |
| `tcp` | The TCP address of the videotex server |
| `ws` | The `ws://` or `wss://` address of a videotex server that uses WebSocket. D-PBX uses it when `tcp` is empty. |
| `exec` | A command that is the server, on its standard input and output |

All the settings of `app.modem` apply. See
[the Go modem](dialplan.md#go-modem).

## WebSocket

Each block of data from the terminal goes to the server as one
WebSocket message. The data of each message from the server goes to
the terminal with no change. The messages to the server have the type
of the last message from the server (text or binary). Before the first
message from the server, D-PBX sends text when `parity` is set (the
data is 7-bit) and binary when not.

## Limits

- The terminal must use G.711 to D-PBX. Set the ATA to G.711 with no
  echo canceller, no silence suppression and a fixed jitter buffer, as
  for other modem calls.
- D-PBX does not decode or change the videotex pages (Videotex
  protocols such as CEPT and the Minitel protocol). It only carries
  the bytes.
- No 75/1200 reverse mode: D-PBX cannot call a terminal and be the
  server side that sends at 75 bit/s.
