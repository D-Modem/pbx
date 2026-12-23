# Test vectors

- `in.pcm`: 100 frames of 8 kHz, 16-bit little-endian audio with tones,
  noise and silence. D-PBX made this file.
- `ref.gsm`: the 33-byte frames that libgsm 1.0.22 makes from `in.pcm`.
- `ref.pcm`: the audio that libgsm 1.0.22 decodes from `ref.gsm`.

libgsm is by Jutta Degener and Carsten Bormann, Technische Universität
Berlin. Its licence lets you use and copy it with this notice.
