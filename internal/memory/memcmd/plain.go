// SPDX-License-Identifier: AGPL-3.0-or-later

package memcmd

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Memory requests written as an ordinary sentence ("remember that my dog is
// called Zeytin", "eski adresimi unut"). Only clear wording counts, and only
// when the whole message is that request: a sentence that merely contains the
// word (a question, a reminder, "forget it") belongs to the model.

const (
	plainRememberMax = 1000 // characters of the message
	plainForgetWords = 12
)

// token is one word of a message: as written, and folded to plain letters
// without the punctuation around it, for comparing with the patterns below.
type token struct {
	raw, w string
}

// closes reports whether punctuation that ends a phrase follows the word.
func (t token) closes() bool { return strings.ContainsAny(t.raw[len(t.raw)-1:], ".,;:!-") }

func (t token) colon() bool { return strings.HasSuffix(t.raw, ":") }

var plainLetters = strings.NewReplacer("ş", "s", "ç", "c", "ğ", "g", "ö", "o", "ü", "u", "’", "", "'", "")

// plainWord is w without diacritics and apostrophes: people type "sunu
// hatirla" and "dont forget" as well.
func plainWord(w string) string { return plainLetters.Replace(Fold(w)) }

func tokens(msg string) []token {
	fields := strings.Fields(msg)
	out := make([]token, 0, len(fields))
	for _, f := range fields {
		core := strings.TrimFunc(f, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if core == "" {
			if len(out) > 0 {
				out[len(out)-1].raw += f // a dash or colon standing alone
			}
			continue
		}
		out = append(out, token{raw: f, w: plainWord(core)})
	}
	return out
}

// starts reports how many tokens one of the phrases takes at the beginning.
func starts(ts []token, phrases ...string) int {
	for _, p := range phrases {
		ws := strings.Fields(p)
		if len(ws) > len(ts) {
			continue
		}
		if slices.EqualFunc(ts[:len(ws)], ws, func(t token, w string) bool { return t.w == w }) {
			return len(ws)
		}
	}
	return 0
}

// ends is starts for the end of the message.
func ends(ts []token, phrases ...string) int {
	for _, p := range phrases {
		if n := len(strings.Fields(p)); n <= len(ts) && starts(ts[len(ts)-n:], p) == n {
			return n
		}
	}
	return 0
}

func rawText(ts []token) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = t.raw
	}
	return strings.TrimFunc(strings.Join(parts, " "), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(".,;:!?-\"“”", r)
	})
}

var (
	politeStart = []string{"please", "lutfen", "hey", "ok", "okay", "tamam", "memo"}
	askStart    = []string{"can you please", "could you please", "would you please", "can you", "could you", "would you"}
	askEnd      = []string{"please", "lutfen", "artik"}

	// "remember that time we …" is a memory of the person, not a request.
	storyWords = []string{"time", "day", "night", "moment", "scene", "episode", "guy", "girl", "movie", "song", "one", "when"}

	keepVerbs = []string{"hatirla", "unutma", "aklinda tut", "aklina yaz"}
	// These say themselves that memory is meant.
	memoryVerbs = []string{"hafizana kaydet", "hafizaya kaydet", "hafizana yaz", "hafizana al", "hafizana ekle", "hafizaya ekle", "hafizanda tut"}
	thisWords   = []string{"sunu", "bunu", "sunlari", "bunlari"}

	forgetEndTR = []string{"unut", "unutur musun", "unutabilir misin", "unutsana"}
	dropEndTR   = []string{"hafizandan sil", "hafizadan sil", "hafizandan cikar", "hafizandan kaldir"}
)

// ParsePlain reads msg as a request to remember or forget something. name is
// Remember or Forget, text what to save or to look for. ok is false for
// everything that is not plainly one of them.
func ParsePlain(msg string) (name, text string, ok bool) {
	msg = strings.TrimSpace(msg)
	if msg == "" || strings.HasPrefix(msg, "/") || len([]rune(msg)) > plainRememberMax {
		return "", "", false
	}
	ts := tokens(msg)
	asked := false
	for {
		if n := starts(ts, politeStart...); n > 0 {
			ts = ts[n:]
		} else if n := starts(ts, askStart...); n > 0 {
			ts, asked = ts[n:], true
		} else {
			break
		}
	}
	for n := ends(ts, askEnd...); n > 0; n = ends(ts, askEnd...) {
		ts = ts[:len(ts)-n]
	}
	question := strings.HasSuffix(msg, "?")
	if text, ok = plainRemember(ts); ok && (!question || asked) && len(Words(text)) >= 2 {
		return Remember, text, true
	}
	if strings.Contains(msg, "\n") || len(ts) > plainForgetWords {
		return "", "", false
	}
	if text, ok = plainForget(ts); ok && len(ContentWords(text)) > 0 {
		return Forget, text, true
	}
	return "", "", false
}

func plainRemember(ts []token) (string, bool) {
	if len(ts) < 3 {
		return "", false
	}
	// "remember that X", "don't forget that X"
	if n := starts(ts, "remember that", "dont forget that", "do not forget that", "never forget that"); n > 0 && n < len(ts) {
		if slices.Contains(storyWords, ts[n].w) {
			return "", false
		}
		return rawText(ts[n:]), true
	}
	// "remember: X", "remember this: X", "save this to your memory: X"
	if n := starts(ts, "remember this", "remember", "save this to your memory", "save this to memory", "save to your memory",
		"save to memory", "add this to your memory", "add to your memory", "add to memory", "unutma", "hatirla"); n > 0 && n < len(ts) && ts[n-1].colon() {
		return rawText(ts[n:]), true
	}
	// "unutma ki X"
	if n := starts(ts, "unutma ki", "sunu unutma ki", "bunu unutma ki"); n > 0 && n < len(ts) {
		return rawText(ts[n:]), true
	}
	// "şunu hatırla: X", "bunu aklında tut X", "hafızana kaydet: X"
	rest, this := ts, false
	if slices.Contains(thisWords, ts[0].w) {
		rest, this = ts[1:], true
	}
	if n := starts(rest, append(slices.Clone(memoryVerbs), keepVerbs...)...); n > 0 && n < len(rest) && (this || rest[n-1].colon()) {
		return rawText(rest[n:]), true
	}
	// "X. Remember this.", "X, don't forget that"
	if n := ends(ts, "remember this", "remember that", "dont forget this", "dont forget that"); n > 0 && n < len(ts) && ts[len(ts)-n-1].closes() {
		return rawText(ts[:len(ts)-n]), true
	}
	// "X bunu unutma", "X olduğunu unutma", "X hafızana kaydet"
	if n := ends(ts, memoryVerbs...); n > 0 && n < len(ts) {
		before := ts[:len(ts)-n]
		if slices.Contains(thisWords, before[len(before)-1].w) {
			before = before[:len(before)-1]
		}
		return rawText(before), len(before) > 0
	}
	if n := ends(ts, keepVerbs...); n > 0 && n+1 < len(ts) {
		before := ts[:len(ts)-n]
		switch last := before[len(before)-1].w; {
		case slices.Contains(thisWords, last):
			return rawText(before[:len(before)-1]), true
		case last == "oldugunu":
			return rawText(before), true
		}
	}
	return "", false
}

func plainForget(ts []token) (string, bool) {
	if len(ts) < 2 {
		return "", false
	}
	// "forget about the tests, just fix the build" is a message for the model.
	for _, t := range ts[:len(ts)-1] {
		if strings.ContainsAny(t.raw[len(t.raw)-1:], ",;.!?") {
			return "", false
		}
	}
	if n := starts(ts, "forget that", "forget about", "forget everything about", "forget anything about", "forget what you know about",
		"forget all about", "stop remembering"); n > 0 && n < len(ts) {
		return rawText(ts[n:]), true
	}
	if starts(ts, "forget my", "forget where", "forget who") > 0 {
		return rawText(ts[1:]), true
	}
	if n := ends(ts, "from your memory", "from memory"); n > 0 {
		if starts(ts, "delete", "remove", "erase") > 0 && n+1 < len(ts) {
			return rawText(ts[1 : len(ts)-n]), true
		}
		return "", false
	}
	if slices.Contains(thisWords, ts[0].w) && ts[1].w == "unut" && ts[1].colon() && len(ts) > 2 {
		return rawText(ts[2:]), true
	}
	if n := ends(ts, append(slices.Clone(dropEndTR), forgetEndTR...)...); n > 0 && n < len(ts) {
		return rawText(ts[:len(ts)-n]), true
	}
	return "", false
}

// emptyWords say nothing about which memory is meant: filler, words for
// "everything", for the conversation itself, and the endings an apostrophe
// splits off a Turkish name.
var emptyWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and that this these those about what who where when with for from has have had are was were you your
		mine his her its our their all any every everything anything something thing things old new told tell said say saying know knew
		just last previous above before message messages conversation chat fact facts user memory memories please
		nin nun dan den tan ten yla yle lar ler
		bir bunu onu sunu bunlari onlari sunlari her sey seyi seyleri hepsi hepsini dedigim dedigimi soyledigim soyledigimi soylediklerimi
		onceki mesaj mesaji mesajlari sohbet sohbeti konusma konusmayi demin once hakkinda bildigin bildigini bildiklerini bildigin ile ilgili
		bilgi bilgiyi bilgisi bilgisini bilgileri bilgilerini oldugunu olan eski yeni kullanici kullanicinin benim bana beni senin lutfen artik gitsin bosver`) {
		emptyWords[w] = true
	}
}

// ContentWords are the words of text worth searching for.
func ContentWords(text string) []string {
	var out []string
	for _, w := range Words(text) {
		if p := plainWord(w); (len([]rune(w)) >= 3 || isNumber(w)) && !emptyWords[p] && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

func isNumber(w string) bool {
	_, err := strconv.Atoi(w)
	return err == nil
}

// Answer is what a person said to "delete these?".
type Answer int

const (
	NoAnswer Answer = iota // the message is about something else
	Yes
	No
	Pick
)

var (
	yesWords = []string{"yes", "yep", "yeah", "sure", "all", "both", "evet", "olur", "hepsi", "hepsini", "ikisini", "onayliyorum"}
	noWords  = []string{"no", "nope", "none", "cancel", "keep", "hayir", "yok", "vazgec", "vazgectim", "iptal", "hicbiri", "hicbirini", "kalsin"}
	// Around an answer, but none by themselves.
	answerFiller = []string{"please", "lutfen", "ok", "tamam", "them", "it", "of", "those", "delete", "forget", "remove", "sil", "unut", "bunu", "onu", "bunlari",
		"onlari", "and", "ve", "ile", "number", "numbers", "numara", "numarayi", "nolu", "numarali", "olani", "olanlari", "only", "just", "yalniz", "sadece", "gerek"}
)

// ParseAnswer reads msg as the answer to a numbered list of n entries. picks
// are the chosen numbers (1-based) for Pick.
func ParseAnswer(msg string, n int) (a Answer, picks []int) {
	ts := tokens(msg)
	if len(ts) == 0 || len(ts) > 12 || strings.HasSuffix(strings.TrimSpace(msg), "?") {
		return NoAnswer, nil
	}
	yes, no, remove := false, false, false
	for _, t := range ts {
		// "1,3" is one word of the message.
		numbers := strings.FieldsFunc(t.w, func(r rune) bool { return !unicode.IsDigit(r) })
		switch {
		case slices.Contains(noWords, t.w):
			no = true
		case slices.Contains(yesWords, t.w):
			yes = true
		case len(numbers) > 0 && strings.IndexFunc(t.w, unicode.IsLetter) < 0:
			for _, s := range numbers {
				k, err := strconv.Atoi(s)
				if err != nil || k < 1 || k > n {
					return NoAnswer, nil
				}
				if !slices.Contains(picks, k) {
					picks = append(picks, k)
				}
			}
		case slices.Contains(answerFiller, t.w):
			remove = remove || slices.Contains([]string{"delete", "forget", "remove", "sil", "unut"}, t.w)
		default:
			return NoAnswer, nil
		}
	}
	switch {
	case no:
		return No, nil
	case len(picks) > 0:
		return Pick, picks
	case yes, remove:
		return Yes, nil
	}
	return NoAnswer, nil
}
