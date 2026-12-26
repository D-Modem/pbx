# Wanted: packet captures and recordings

We need packet captures and audio recordings from some phone systems
and lines. With them, D-PBX can learn to speak these protocols, and we
can test the code against real equipment. If you have one of these
systems, please help.

## High priority: protocols with no public information

We have no public description of these protocols, or no description of
the full sequence of a call. Without captures, we cannot start the work.
Capture all traffic between one phone and its call server. Do the steps
in [Phone steps](#phone-steps).

### Alcatel-Lucent (NOE)

- **Call server:** OmniPCX Office (OXO) or OmniPCX Enterprise (OXE).
- **Phones:** IP Touch 4008, 4018, 4028, 4038 or 4068, or Premium
  DeskPhone 8018, 8028, 8058 or 8068. Use the standard model, not the
  SIP model.
- **Do not send:** captures of the 4019, 4029 or 4039. These are
  digital phones, not IP phones.

### Mitel (MiNET)

- **Call server:** MiVoice Business (also 3300 ICP or MCD), or MiVoice
  Office 250.
- **Phones:** 5300 series (5312, 5320, 5330, 5340) or 6900 series
  (6920, 6930, 6940) with MiNET firmware.
- **Do not send:** captures from MiVoice 5000 or MiVoice Connect. These
  systems use other protocols.

## Protocols with public information

Public documents describe these protocols. Captures from real
equipment let us test our code and find where the equipment is
different from the documents.

### Phones

Do the steps in [Phone steps](#phone-steps).

#### Nortel and Avaya (UNISTIM)

- **Call server:** Communication Server 1000 (CS1000) or Business
  Communications Manager (BCM).
- **Phones:** IP Phone 1120E, 1140E, 1150E, 1220, 1230 or 2004.

#### Cisco (SCCP)

- **Call server:** Cisco Unified Communications Manager (CallManager)
  or Communications Manager Express (CME).
- **Phones:** 7940, 7960, 7941, 7961, 7965 or 7975 with SCCP firmware.
- **Also send:** the files that the phone gets from the TFTP server
  when it starts. Remove the passwords from these files first.

### Gateways and video endpoints

#### MGCP gateways

- **Equipment:** a Cisco VG224, VG202 or VG204, or a router with MGCP
  voice ports, on CallManager.
- **Capture:** the gateway start, and a call in and a call out on one
  analog port.

#### H.323 endpoints

- **Equipment:** a Polycom HDX or a Tandberg (Cisco TelePresence)
  video endpoint, or an H.323 gateway.
- **Capture:** a call in and a call out with audio and video, and a
  call with DTMF digits.

### Lines between systems

#### QSIG and DPNSS

- **Equipment:** a PRI (E1 or T1) tie line between two PBXs. Avaya,
  Siemens HiPath or OpenScape, Mitel, Nortel and Alcatel-Lucent systems
  are all useful.
- **Capture:** the D-channel messages of these calls:
  - A basic call, with the name of the caller on the display.
  - A transfer to the other PBX.
  - A call forwarded to the other PBX.
  - A message waiting lamp that the other PBX turns on.
  - A callback on busy (CCBS) to a phone on the other PBX.
- **How:** most PBXs can record a D-channel trace in their own
  administration tools. A trace from such a tool is sufficient. Tell us
  the PBX, the software version and the QSIG or DPNSS variant.

#### MFC-R2 and E1 CAS

- **Equipment:** an E1 line from a carrier with R2 signals.
- **Capture:** a call in and a call out, as a DAHDI trace or as audio
  of the channel. Tell us the country and the carrier, because each
  country uses a different R2 variant.

#### ISDN call completion

- **Equipment:** an ISDN PRI or BRI line from a carrier that offers
  call completion (CCBS or CCNR).
- **Capture:** the D-channel messages when you request a callback on a
  busy number, and when the carrier calls you back.

### Desk phone remote control

- **Equipment:** a Yealink, Snom, Grandstream or Fanvil phone with
  uaCSTA, or a Polycom or Cisco phone with push requests.
- **Capture:** the SIP traffic when a CTI application or the call
  server answers, holds and ends a call on the phone, and when it sends
  a text message to the display.

### Audio recordings

Record these as WAV files at 8000 Hz or more.

- **Telex:** the audio of a real telex line, or an i-Telex connection.
  Tell us the speed (50 or 75 baud) and the signal type.
- **ADSI phones:** the audio when an ADSI phone answers the alert tone
  (CAS) of a call server. Tell us the model of the phone.

## Phone steps

Do these steps one at a time, and write down the time of each step:

1. Connect the phone to power and let it start and register.
2. Lift the handset, dial a number on the same system, and end the call.
3. Receive a call. Answer it, then end it.
4. Put a call on hold, then continue the call.
5. Transfer a call to a different phone.
6. Make a three-party conference.
7. Push each key on the phone, and open each menu on the display.
8. Leave a voicemail message for the phone. Listen to it from the phone.
9. Disconnect the phone from the network for 1 minute, then connect it
   again.

One capture of 10 to 15 minutes is sufficient.

## How to capture traffic

1. Connect the device and the laptop to a managed switch.
2. Set port mirroring on the switch: copy the traffic of the device
   port to the laptop port.
3. On the laptop, start Wireshark on that port.
4. Do the steps for the device.
5. Save the capture as a `.pcapng` file.

## Before you send

A capture can contain private data. Do these checks:

- Use test extensions and test numbers, not real customer numbers.
- Change the passwords of the devices after the capture, or use
  temporary passwords.
- Tell us the model and the firmware version of each device.

## How to send

Open a pull request that adds the files to
`testdata/captures/<vendor>/<model>/`. Add a `notes.md` file in the
same folder with the steps, their times and the versions. Each commit
needs the sign-off line (refer to [CONTRIBUTING.md](CONTRIBUTING.md)).

If the file is too large for a pull request, open an issue with a link
to the file.
