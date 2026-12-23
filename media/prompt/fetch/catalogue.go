package fetch

import (
	"fmt"
	"slices"
	"strings"
)

// License is the license of a prompt set.
type License struct {
	Name string // the short name, for example "CC-BY-SA-3.0"
	URL  string // the text of the license
	// ShareAlike tells that changed prompts (for example a prompt
	// that you edit or record again from the set) must have the same
	// license. Playing the prompts and changing their file format do
	// not change the prompts.
	ShareAlike bool
}

// The licenses of the sets in the catalogue.
var (
	ccBY30   = License{Name: "CC-BY-3.0", URL: "https://creativecommons.org/licenses/by/3.0/"}
	ccBYSA30 = License{Name: "CC-BY-SA-3.0", URL: "https://creativecommons.org/licenses/by-sa/3.0/", ShareAlike: true}
	ccBYSAIT = License{Name: "CC-BY-SA-3.0-IT", URL: "https://creativecommons.org/licenses/by-sa/3.0/it/", ShareAlike: true}
	gpl2     = License{Name: "GPL-2.0", URL: "https://www.gnu.org/licenses/old-licenses/gpl-2.0.html", ShareAlike: true}
	bsd2     = License{Name: "BSD-2-Clause", URL: "https://opensource.org/license/bsd-2-clause"}
)

// Format is the audio format of the files in the archive of a set.
type Format string

// The formats that Fetch can install. WAV files are copied. GSM files
// are converted to WAV with Fetcher.ConvertGSM.
const (
	WAV Format = "wav"
	GSM Format = "gsm"
)

// Set is one prompt set that Fetch can download.
type Set struct {
	ID        string  // the name on the command line, for example "asterisk-core-en"
	Language  string  // the language folder, for example "en_GB"
	Title     string  // what the set is
	Voice     string  // the voice artist or studio
	Copyright string  // the copyright notice of the prompts
	License   License // the license of the prompts
	Homepage  string  // where the set comes from
	URL       string  // the archive (.tar.gz); a fixed version
	SHA256    string  // the hash of the archive, as hex
	Size      int64   // the size of the archive in bytes
	Format    Format  // the format of the audio files in the archive
	// Strip is the start of the path of each audio file in the archive,
	// before the prompt name. Files outside Strip are not prompts.
	Strip string
	// Drop is a folder name to remove from each path, for archives that
	// put the language under each folder ("digits/de/1.gsm"). Empty for
	// none.
	Drop string
	// Note is an added condition of the license holder, for the
	// attribution file. Empty for none.
	Note string
}

// The hosts of the sets.
const (
	asteriskSounds = "https://downloads.asterisk.org/pub/telephony/sounds/releases/"
	debianPool     = "https://deb.debian.org/debian/pool/main/a/"
)

// asterisk returns a set of the Asterisk project in WAV format, 8000 Hz.
//
//   - kind: "core" or "extra".
//   - lang: the language of Asterisk, for example "en_GB".
//   - version: the release of the set.
func asterisk(kind, lang, version, title, voice, copyright string, lic License, sha string, size int64) Set {
	return Set{
		ID:        "asterisk-" + kind + "-" + lang,
		Language:  lang,
		Title:     "Asterisk " + kind + " sounds " + version + ", " + title,
		Voice:     voice,
		Copyright: copyright,
		License:   lic,
		Homepage:  "https://downloads.asterisk.org/pub/telephony/sounds/",
		URL:       asteriskSounds + "asterisk-" + kind + "-sounds-" + lang + "-wav-" + version + ".tar.gz",
		SHA256:    sha,
		Size:      size,
		Format:    WAV,
	}
}

// Catalogue is the list of the sets that Fetch can download. Each set
// has a fixed version and hash, so that a changed archive on the server
// is refused.
var Catalogue = []Set{
	asterisk("core", "en", "1.6.1", "English (United States)", "Allison Smith",
		"Copyright (C) 2003-2008 Allison Smith", ccBYSA30,
		"07ad543764567ea235d3a96dcd15ecce4521855efc295de6f5443299c331ec0b", 20176188),
	asterisk("extra", "en", "1.5.2", "English (United States)", "Allison Smith",
		"Copyright (C) 2003-2012 Allison Smith", ccBYSA30,
		"8505428482c4fd0790927a9ef63ade0cefdaf95a769575443a7a0a1ce568b2a3", 35362826),
	asterisk("core", "en_AU", "1.6.1", "English (Australia)", "Cameron (CAMSOWN)",
		"Copyright (C) 2010-2013 CAMSOWN.com", ccBY30,
		"869a201a2052e292395b7a37ef7c5ca3eadfe6cf6b9208a2650321d125e08f15", 13048433),
	asterisk("core", "en_GB", "1.6.1", "English (United Kingdom)", "Jay Benham (SoundAnswers)",
		"Copyright (C) 2008-2013 Jay Benham", ccBY30,
		"0d1f341426283a26f8c02e891cc87c75e63598a519496cbaddacd8ae776e8773", 18643445),
	asterisk("extra", "en_GB", "1.5.2", "English (United Kingdom)", "Jay Benham (SoundAnswers)",
		"Copyright (C) 2008-2013 Jay Benham", ccBY30,
		"21dfcbadffefcbd48980dbf873cdba23fb348843a018aabe3c09d6daaa15e64d", 25252034),
	asterisk("core", "en_NZ", "1.6.1", "English (New Zealand)", "Rover Voice Services",
		"Copyright (C) 2014-2017 Rover Voice Services", ccBY30,
		"7f9e2fd7c385e867fc60f885722d01c8b5cb6e7db02f4800467ec6cc0dc8773f", 15838914),
	asterisk("core", "es", "1.6.1", "Spanish", "Allison Smith",
		"Copyright (C) 2003-2008 Allison Smith", ccBYSA30,
		"4486234639392254da452f03d835e89c37416367b11cc8c76bc8492151ac4ebe", 25834855),
	asterisk("core", "fr", "1.6.1", "French", "June Wallack",
		"Copyright (C) 2006-2008 June Wallack", ccBYSA30,
		"43a5d591dc3e70c2e2c0b4c41b21980efb4de4c949172ffddb03a7ae5819f8ed", 20726064),
	asterisk("extra", "fr", "1.5.2", "French", "June Wallack",
		"Copyright (C) 2006-2008 June Wallack", ccBYSA30,
		"a742bef8258eff0212d1843c4bb717a7d8bbef17b1360244595a71581da03e7b", 22856532),
	asterisk("core", "it", "1.6.1", "Italian", "Carlo Flora",
		"Copyright (C) 2012 Carlo Flora", ccBYSA30,
		"5dd007716a64f9599e47a9ce51ec6decb93221846d2d5b694120ae85f891ed13", 19756185),
	asterisk("core", "ja", "1.6.1", "Japanese", "Ryoko Sonoda (QLOOG, Inc.)",
		"Copyright (C) 2014 QLOOG, Inc.", ccBY30,
		"f7bd2b21d72e3538f0f5d7331dbd3dbd56a9cdb339a789daabe689f5a33e484f", 20475859),
	asterisk("core", "ru", "1.6.1", "Russian", "ivrvoice.ru",
		"ivrvoice.ru, sponsored by pbxware.ru", ccBY30,
		"db52d0a1828f6ee0c211f5c30fa5b8e35753e3bcff3d9ec6fa3e1cdc833954bf", 20347533),
	asterisk("core", "sv", "1.6.1", "Swedish", "Tove Hjelm (The Nordic Voice)",
		"Copyright (C) 2014-2015 The Nordic Voice", ccBYSA30,
		"1c93397bc60d2ef866dc20ce516af892bca5d9641c8017f9acbf759c6958776d", 15042378),
	{
		ID: "debian-de", Language: "de",
		Title:     "German prompts 2.0 (Debian asterisk-prompt-de)",
		Voice:     "Beronet GmbH / 8hertz GmbH",
		Copyright: "Copyright Beronet GmbH / 8hertz GmbH",
		License:   gpl2,
		Homepage:  "https://packages.debian.org/sid/asterisk-prompt-de",
		URL:       debianPool + "asterisk-prompt-de/asterisk-prompt-de_2.0.orig.tar.gz",
		SHA256:    "21d5e78654cbb729d0ccb5a4d2206b15b550e8c28e2401971bcfc59e0c11e961", Size: 1435752,
		Format: GSM, Strip: "ast_prompts_de_v2_0/var/lib/asterisk/sounds/", Drop: "de",
		Note: "The archive has no license file. The license is from the copyright file of the Debian package.",
	},
	{
		ID: "debian-it-menardi", Language: "it_menardi",
		Title:     "Italian prompts 1.4.22 (Debian asterisk-prompt-it)",
		Voice:     "Paola Dal Zot",
		Copyright: "Copyright (C) 2006-2011 Marco Menardi and Paola Dal Zot",
		License:   ccBYSAIT,
		Homepage:  "http://www.voip.ammdomus.it",
		URL:       debianPool + "asterisk-prompt-it/asterisk-prompt-it_1.4.22+mm20110907.orig-wav.tar.gz",
		SHA256:    "f46e3a3821f18f95070ee60a6841b1af6ea2d4d6333c9a4e174c1f3d5bfcf6f3", Size: 20970888,
		Format: WAV, Strip: "it/",
		Note: "The license holders ask that the end users can see that Marco Menardi and Paola Dal Zot made the prompts, " +
			"and the address http://www.voip.ammdomus.it, where new prompts are available.",
	},
	{
		ID: "debian-es-co", Language: "es_CO",
		Title:     "Spanish (Colombia) prompts 2007-04-03 (Debian asterisk-prompt-es-co)",
		Voice:     "July E. Jiménez (Avatar Ltda.)",
		Copyright: "Copyright Avatar Ltda.",
		License:   gpl2,
		Homepage:  "https://packages.debian.org/sid/asterisk-prompt-es-co",
		URL:       debianPool + "asterisk-prompt-es-co/asterisk-prompt-es-co_0.20070403.orig.tar.gz",
		SHA256:    "2b3995f6c23585f0b11ac08c203315e7316ea11d5203643a62f9724556c7a80b", Size: 1004351,
		Format: GSM, Strip: "asterisk-prompt-es-co-20070403/",
	},
	{
		ID: "debian-fr-armelle", Language: "fr_armelle",
		Title:     "French prompts 2007-06-13 (Debian asterisk-prompt-fr-armelle)",
		Voice:     "Armelle Desjardins",
		Copyright: "Copyright (C) 2006 Michel Gutierrez",
		License:   bsd2,
		Homepage:  "https://packages.debian.org/sid/asterisk-prompt-fr-armelle",
		URL:       debianPool + "asterisk-prompt-fr-armelle/asterisk-prompt-fr-armelle_20070613.orig.tar.gz",
		SHA256:    "c12884249224cafd0997955440450cb09780a84f3b042d5715f9cf3b8f098957", Size: 1492652,
		Format: GSM, Strip: "fr/",
	},
}

// Find returns the sets of a list. Each item of the list is a set ID,
// a language folder (all the sets of that folder), or "all".
//
//   - spec: the items, separated by commas, for example
//     "asterisk-core-en,fr".
func Find(spec string) ([]Set, error) {
	var out []Set
	add := func(s Set) {
		if !slices.ContainsFunc(out, func(o Set) bool { return o.ID == s.ID }) {
			out = append(out, s)
		}
	}
	for item := range strings.SplitSeq(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		found := false
		for _, s := range Catalogue {
			if item == "all" || item == s.ID || item == s.Language {
				add(s)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("fetch: %q is not a set or a language of the catalogue", item)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("fetch: no sets in %q", spec)
	}
	return out, nil
}
