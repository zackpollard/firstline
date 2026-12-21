package redact

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

// JSON masks each key and value of a JSON text by itself, and writes a line for each. Masked as
// a whole, a text that ends like the start of a credential would take the next field's label
// along. What its key, or a name beside it, calls a credential is masked whatever it is.
// Secrets changes nothing more in the result.
func JSON(raw []byte) (string, error) { return NewJSONMasker().Mask(raw) }

// JSONMasker does what JSON does and remembers each line, which makes it quick to mask almost
// the same again.
type JSONMasker struct {
	keys  map[string]jsonKey
	lines map[string]jsonLine
}

type jsonKey struct {
	text   string
	secret bool // it names a credential
}

type jsonLine struct {
	text  string
	named bool // it names a credential that a value beside it holds
}

func NewJSONMasker() *JSONMasker {
	return &JSONMasker{keys: map[string]jsonKey{}, lines: map[string]jsonLine{}}
}

func (m *JSONMasker) Mask(raw []byte) (string, error) {
	if !json.Valid(raw) {
		return "", errors.New("mask JSON: it isn't valid")
	}
	w := jsonWriter{JSONMasker: m, in: json.NewDecoder(bytes.NewReader(raw))}
	w.in.UseNumber()
	w.value("", false, nil)
	return w.out.String(), nil
}

// jsonWriter ignores the errors of its decoder, because it only gets valid JSON.
type jsonWriter struct {
	*JSONMasker
	in  *json.Decoder
	out strings.Builder
}

// value writes the next value, behind its key if it has one. It says whether the two name a
// credential, and beside whether the field before them does.
func (w *jsonWriter) value(indent string, beside bool, key *string) (named bool) {
	token, _ := w.in.Token()
	named = w.line(beside, key, token)
	open, nested := token.(json.Delim)
	if !nested {
		return named
	}
	end := ""
	beside = false
	for w.in.More() {
		if end != "" {
			w.out.WriteByte(',')
		}
		end = "\n" + indent
		w.out.WriteString(end + " ")
		if open == '[' {
			w.value(indent+" ", false, nil)
			continue
		}
		key := w.key()
		if key.secret || (named || beside) && strings.EqualFold(key.text, "value") {
			var hidden json.RawMessage
			_ = w.in.Decode(&hidden)
			w.line(beside, &key.text, mask)
			beside = false
			continue
		}
		beside = w.value(indent+" ", beside, &key.text)
		// A display-name only belongs to a value right after it.
		named = named || beside && strings.EqualFold(key.text, "name")
	}
	token, _ = w.in.Token()
	w.out.WriteString(end + written(token))
	return false
}

func (w *jsonWriter) key() jsonKey {
	token, _ := w.in.Token()
	name := token.(string)
	key, ok := w.keys[name]
	if !ok {
		key.text = maskText(name)
		// As a setting, or as a header.
		key.secret = hasSecret(key.text+"=x") || hasSecret(key.text+": Bearer x")
		w.keys[name] = key
	}
	return key
}

// line writes a key and a value, or the bracket that opens one, and says if they name a credential.
func (w *jsonWriter) line(beside bool, key *string, value any) (named bool) {
	before := ""
	if beside {
		before = nameLine
	}
	asked := before + spell(written, key, value)
	line, ok := w.lines[asked]
	if !ok {
		line = settle(before, key, value)
		w.lines[asked] = line
	}
	w.out.WriteString(line.text)
	return line.named
}

// nameLine stands for any line that names a credential, however long that one is.
const nameLine = "\"name\": \"token\",\n"

func hasSecret(text string) bool { return Secrets(text) != text }

// settle finds a way to write a line that Secrets leaves alone, whatever comes on the next one.
func settle(before string, key *string, value any) jsonLine {
	// If this line names a credential, the next one may hold it.
	const next = "\nvalue: x"
	after := `,"value": "x"`
	text, isText := value.(string)
	if isText {
		text = maskText(text)
		value = text
	}
	if line := spell(written, key, value); !hasSecret(before + line + after) {
		return jsonLine{text: line}
	}
	named := false
	if isText && text != mask {
		// Without the quotes and escapes of JSON, are the two a credential or do they name one?
		together := text
		if key != nil {
			together = *key + ": " + text
		}
		if hasSecret(together) {
			return settle(before, key, mask)
		}
		if named = hasSecret(together+next) && !hasSecret(text+next); named {
			after = ""
		}
	}
	for _, how := range []func(any) string{written, guarded} {
		if line := spell(how, key, value); !hasSecret(before + line + after) {
			return jsonLine{line, named}
		}
	}
	if isText && text != mask {
		return settle(before, key, mask)
	}
	return jsonLine{text: written(mask) + ": " + written(value)}
}

func spell(how func(any) string, key *string, value any) string {
	if key == nil {
		return how(value)
	}
	return how(*key) + ": " + how(value)
}

// written is a value or a bracket as JSON has it.
func written(v any) string {
	if bracket, ok := v.(json.Delim); ok {
		return bracket.String()
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // a string, a number, true, false or null
	return strings.TrimSuffix(b.String(), "\n")
}

// guarded is written with escapes for what makes a text look like a credential: the sign after
// a name, the dash of a flag, or the colon of a URL. Whoever decodes it gets the same text.
func guarded(v any) string {
	if _, ok := v.(string); !ok {
		return written(v)
	}
	text := written(v)
	for _, re := range hinges {
		text = re.ReplaceAllStringFunc(text, hingeEscapes.Replace)
	}
	return text
}

var (
	hinges = []*regexp.Regexp{
		regexp.MustCompile(`(?i)--(?:[a-z]+[-_])*(?:pass|pwd|key|` + credential + `)|[ \t]-p|://`),
		regexp.MustCompile(`(?i)(?:(?:` + credential + `|cookie|authorization)[A-Z0-9_]*|pass|pwd|name|value)(?:\\?["'])?` + gap + `[=:]`),
	}
	hingeEscapes = strings.NewReplacer("=", `\u003d`, ":", `\u003a`, "-", `\u002d`)
)

const (
	setting = `(?i)(` + secretName + `(?:\\?["'])?[ \t]*[=:][ \t]*)`
	// bareInJSON ends at a line break, a tab or a quote as JSON writes them.
	bareInJSON = `(?:[^\s,;&"'}\\]|\\[^nrt"])+`
)

var (
	quotedSetting = regexp.MustCompile(setting + quoted)
	// inJSON finds credentials that only show when a text is written as JSON. There a backslash
	// before an n isn't a line break, a line starts after a lone carriage return, and what's in
	// quotes can have several lines. The last one is for quotes that were cut off.
	inJSON = []*regexp.Regexp{
		cookie, cookieField, quotedSetting, namedInJSON,
		longFlag(bareInJSON), passwordAfterP(`(?:[^\\\r\n;|&]|\\[^nr])`, bareInJSON),
		regexp.MustCompile(setting + `\\"` + bareInJSON),
	}
)

// maskText masks a text that is in JSON, as it reads by itself and as it reads there. A cookie
// or a flag can take the name of a setting and leave its quoted value, and with stray quotes a
// setting can do the same to them. So it's masked in either order.
func maskText(text string) string {
	masked := inBoth(Secrets(text), Secrets(maskValues(quotedSetting, text)))
	return maskInside(inBoth(masked, Secrets(maskInside(text, quotedSetting))), inJSON...)
}

// maskInside masks a text the way JSON writes it.
func maskInside(text string, patterns ...*regexp.Regexp) string {
	inside := written(text)
	inside = inside[1 : len(inside)-1]
	for _, re := range patterns {
		inside = maskValues(re, inside)
	}
	if json.Unmarshal([]byte(`"`+inside+`"`), &text) != nil {
		return mask
	}
	return text
}

// inBoth is what two ways to mask the same text agree on: how it starts and how it ends, for each
// line if they left the same lines. All that lies between is masked, so neither shows what the
// other one hid.
func inBoth(a, b string) string {
	if a == b {
		return a
	}
	if x, y := strings.Split(a, "\n"), strings.Split(b, "\n"); len(x) > 1 && len(x) == len(y) {
		for i := range x {
			x[i] = inBoth(x[i], y[i])
		}
		return strings.Join(x, "\n")
	}
	start := 0
	for start < min(len(a), len(b)) && a[start] == b[start] {
		start++
	}
	end := 0
	for end < min(len(a), len(b))-start && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	first, last := a[:start], a[len(a)-end:]
	// Not half a mask or half a character.
	for i := range len(mask) {
		if part := mask[:len(mask)-i]; strings.HasSuffix(first, part) {
			first = strings.TrimSuffix(first, part)
			break
		}
	}
	for i := range len(mask) {
		if part := mask[i:]; strings.HasPrefix(last, part) {
			last = strings.TrimPrefix(last, part)
			break
		}
	}
	return strings.ToValidUTF8(first, "") + mask + strings.ToValidUTF8(last, "")
}
