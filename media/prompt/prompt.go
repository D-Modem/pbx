// Package prompt plays a sound to a caller and reads the keys that the
// caller presses, as the voice menus of a PBX do. A key stops the
// sound (barge-in).
package prompt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/D-Modem/pbx/media/dtmf"
	"github.com/D-Modem/pbx/media/tone"
	"github.com/D-Modem/pbx/media/tts"
	"github.com/D-Modem/pbx/media/wav"
	"github.com/D-Modem/pbx/module"
)

// Entry is how Ask reads the keys of one answer.
type Entry struct {
	Max     int           // the most keys
	End     byte          // the key that ends the entry, usually '#'; 0 for none
	Wait    time.Duration // the time for the first key after the sound
	Between time.Duration // the time for each next key
}

// Ask plays the sound and returns the keys. A key during the sound
// stops the sound and counts as the first key. With no key in time, it
// returns dtmf.ErrTimeout.
//
//   - p: the player of the call.
//   - keys: the key reader of the call.
//   - src: the sound; nil for none.
//   - e: how to read the keys.
func Ask(ctx context.Context, p *tone.Player, keys *dtmf.Reader, src tone.Source, e Entry) (string, error) {
	if src != nil {
		first, err := playUntilKey(ctx, p, keys, src)
		if err != nil {
			return "", err
		}
		if first != 0 {
			return rest(ctx, keys, first, e)
		}
	}
	return keys.Collect(ctx, e.Max, e.End, e.Wait, e.Between)
}

// playUntilKey plays the sound until it ends or a key arrives. It
// returns the key, or 0 if the sound ended.
func playUntilKey(ctx context.Context, p *tone.Player, keys *dtmf.Reader, src tone.Source) (byte, error) {
	pctx, stop := context.WithCancel(ctx)
	defer stop()
	played := make(chan error, 1)
	go func() { played <- p.Play(pctx, src, 0) }()
	select {
	case k := <-keys.Keys():
		stop()
		<-played // the player is free again
		return k, nil
	case err := <-played:
		return 0, err
	case <-ctx.Done():
		stop()
		<-played
		return 0, ctx.Err()
	}
}

// PlayUntilKey plays a sound until it ends or the caller presses a
// key. It returns the key, or 0 if the sound ended. The key is not
// given to the key reader again.
func PlayUntilKey(ctx context.Context, p *tone.Player, keys *dtmf.Reader, src tone.Source) (byte, error) {
	return playUntilKey(ctx, p, keys, src)
}

// rest reads the keys after a first key that stopped the sound.
func rest(ctx context.Context, keys *dtmf.Reader, first byte, e Entry) (string, error) {
	if first == e.End && e.End != 0 {
		return "", nil
	}
	if e.Max <= 1 {
		return string(first), nil
	}
	more, err := keys.Collect(ctx, e.Max-1, e.End, e.Between, e.Between)
	if errors.Is(err, dtmf.ErrTimeout) {
		err = nil // the first key is an answer
	}
	return string(first) + more, err
}

// Speak returns the speech of a text as a Source, with the speech
// engine of the host.
//
//   - sp: the host of the app (module.Speaker).
//   - text: the words.
func Speak(ctx context.Context, sp module.Speaker, text string) (tone.Source, error) {
	s, err := sp.Speak(ctx, text)
	if err != nil {
		return nil, err
	}
	return tone.Samples(s), nil
}

// SpeakOrBeep is Speak, but without a speech engine it returns a beep
// in place of the text and logs a warning, so that a menu still works.
//
//   - sp: the host of the app (module.Speaker).
//   - text: the words; "" gives nil.
//   - log: the logger of the app.
func SpeakOrBeep(ctx context.Context, sp module.Speaker, text string, log *slog.Logger) (tone.Source, error) {
	if text == "" {
		return nil, nil
	}
	src, err := Speak(ctx, sp, text)
	if errors.Is(err, module.ErrNoSpeech) {
		log.Warn("prompt: no text-to-speech engine; a beep in place of the text", "text", text)
		return tone.Beep.Source(), nil
	}
	return src, err
}

// LoadWAV reads a WAV file as a Source at 8000 Hz.
//
//   - path: the file.
func LoadWAV(path string) (tone.Source, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadWAV(f, path)
}

// ReadWAV decodes a WAV file as a Source at 8000 Hz.
//
//   - r: the bytes of the file.
//   - name: the name of the file, for the error.
func ReadWAV(r io.Reader, name string) (tone.Source, error) {
	s, rate, err := wav.Decode(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return tone.Samples(wav.Resample(s, rate, tts.Rate)), nil
}

// Digits returns the words that say each digit of s, one by one, for
// example "2 0 1" for "201" in place of "two hundred one".
func Digits(s string) string {
	names := map[rune]string{'*': "star", '#': "pound", '+': "plus"}
	var out []byte
	for _, r := range s {
		if len(out) > 0 {
			out = append(out, ", "...)
		}
		if n, ok := names[r]; ok {
			out = append(out, n...)
		} else {
			out = append(out, string(r)...)
		}
	}
	return string(out)
}

// Phrase returns the recorded prompts of a phrase, or the speech of its
// text if a prompt is missing. Without both, it returns a beep in place
// of the text and logs a warning (see SpeakOrBeep).
//
//   - p: the prompts of the host (module.Prompts); nil for none.
//   - sp: the speech engine of the host (module.Speaker).
//   - lang: the language of the prompts; "" is the default language.
//   - names: the prompt names, for example "vm-youhave" followed by
//     Number(3); none for speech only.
//   - text: the same words as text, for the speech engine.
//   - log: the logger of the app.
func Phrase(ctx context.Context, p module.Prompts, sp module.Speaker, lang string, names []string, text string, log *slog.Logger) (tone.Source, error) {
	if p != nil && len(names) > 0 {
		s, err := p.Prompt(ctx, lang, names...)
		if err == nil {
			return tone.Samples(s), nil
		}
		if !errors.Is(err, module.ErrNoPrompt) {
			return nil, err
		}
		log.Debug("prompt: a prompt is missing; speech in place of the prompts", "names", names, "err", err)
	}
	return SpeakOrBeep(ctx, sp, text, log)
}
