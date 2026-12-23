// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpinstall

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
)

// Editing an agent's JSON configuration: one entry is added or removed, and
// everything else keeps its order and its exact values. (Going through a Go
// map would sort the user's settings by name and rewrite long numbers.) A
// file with comments is not JSON and is never written; the caller shows the
// user what to add instead.

const serverName = "memo"

var errEntryExists = errors.New("there is already a server named \"memo\"; remove it first")

// object is a JSON object with its keys in the order of the file.
type object struct {
	keys []string
	vals map[string]json.RawMessage
}

func parseObject(data []byte) (*object, error) {
	o := &object{vals: map[string]json.RawMessage{}}
	if len(bytes.TrimSpace(data)) == 0 {
		return o, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil {
		return nil, err
	} else if tok != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		if _, dup := o.vals[key]; dup {
			return nil, fmt.Errorf("%q appears twice", key)
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		o.set(key, v)
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("text after the end")
	}
	return o, nil
}

func (o *object) set(key string, v json.RawMessage) {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
}

func (o *object) remove(key string) {
	delete(o.vals, key)
	o.keys = slices.DeleteFunc(o.keys, func(k string) bool { return k == key })
}

func (o *object) bytes() json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(plainJSON(k))
		b.WriteByte(':')
		b.Write(o.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes()
}

// plainJSON is json.Marshal without turning <, > and & into \u escapes.
func plainJSON(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v) // strings, string lists and maps cannot fail
	return bytes.TrimSpace(b.Bytes())
}

// addEntry puts the memo entry below parents. had is how many of the parents
// were there before, so that removing the entry can undo exactly the rest.
func addEntry(data json.RawMessage, parents []string, entry any) (out json.RawMessage, had int, err error) {
	o, err := parseObject(data)
	if err != nil {
		return nil, 0, err
	}
	if len(parents) == 0 {
		if _, ok := o.vals[serverName]; ok {
			return nil, 0, errEntryExists
		}
		o.set(serverName, plainJSON(entry))
		return o.bytes(), 0, nil
	}
	child, ok := o.vals[parents[0]]
	below, n, err := addEntry(child, parents[1:], entry)
	if err != nil {
		return nil, 0, err
	}
	if ok {
		had = 1 + n
	}
	o.set(parents[0], below)
	return o.bytes(), had, nil
}

// removeEntry is the reverse of addEntry; parents beyond the first had that
// are empty now were added by Memo and go too.
func removeEntry(data json.RawMessage, parents []string, had int) (out json.RawMessage, removed bool, err error) {
	o, err := parseObject(data)
	if err != nil {
		return nil, false, err
	}
	if len(parents) == 0 {
		_, removed = o.vals[serverName]
		o.remove(serverName)
		return o.bytes(), removed, nil
	}
	child, ok := o.vals[parents[0]]
	if !ok {
		return data, false, nil
	}
	below, removed, err := removeEntry(child, parents[1:], had-1)
	if err != nil {
		return nil, false, err
	}
	if removed && had <= 0 && string(below) == "{}" {
		o.remove(parents[0])
	} else {
		o.set(parents[0], below)
	}
	return o.bytes(), removed, nil
}

// indented lays data out like the file it came from.
func indented(data json.RawMessage, like []byte) []byte {
	indent := "  "
	if i := bytes.IndexByte(like, '\n'); i >= 0 {
		line := like[i+1:]
		if ws := line[:len(line)-len(bytes.TrimLeft(line, " \t"))]; len(ws) > 0 && len(ws) <= 8 {
			indent = string(ws)
		}
	}
	var b bytes.Buffer
	if json.Indent(&b, data, "", indent) != nil {
		return data
	}
	b.WriteByte('\n')
	return b.Bytes()
}

// hasObject reports whether the file has an object at the given keys.
func hasObject(path string, keys ...string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, k := range keys {
		o, err := parseObject(data)
		if err != nil {
			return false
		}
		v, ok := o.vals[k]
		if !ok {
			return false
		}
		data = v
	}
	_, err = parseObject(data)
	return err == nil
}
