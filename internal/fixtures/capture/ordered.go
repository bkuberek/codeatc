package capture

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// object is a JSON object that keeps the order of its keys, so a redacted record reads like the original.
type object struct {
	keys []string
	vals map[string]any
}

func newObject() *object { return &object{vals: map[string]any{}} }

func (o *object) set(key string, v any) {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = v
}

func (o *object) get(key string) (any, bool) {
	v, ok := o.vals[key]
	return v, ok
}

// decodeOrdered parses one JSON value. Objects keep their key order and numbers keep their text.
func decodeOrdered(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := readValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the JSON value")
	}
	return v, nil
}

func readValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil // string, json.Number, bool or nil
	}
	switch delim {
	case '{':
		obj := newObject()
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, fmt.Errorf("object key %v is not a string", keyTok)
			}
			val, err := readValue(dec)
			if err != nil {
				return nil, err
			}
			obj.set(key, val)
		}
		if _, err := dec.Token(); err != nil { // the closing brace
			return nil, err
		}
		return obj, nil
	case '[':
		arr := []any{}
		for dec.More() {
			val, err := readValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if _, err := dec.Token(); err != nil { // the closing bracket
			return nil, err
		}
		return arr, nil
	}
	return nil, fmt.Errorf("unexpected delimiter %v", delim)
}

// encodeOrdered writes a value as compact JSON, or, when indent is set, as indented JSON in the style of
// Python's json.dumps(indent=2). Strings are written without HTML escapes, so a placeholder reads <redacted>.
func encodeOrdered(v any, indent string) ([]byte, error) {
	var b bytes.Buffer
	if err := writeValue(&b, v, indent, 0); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeValue(b *bytes.Buffer, v any, indent string, level int) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case json.Number:
		b.WriteString(x.String())
	case string:
		return writeString(b, x)
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case *object:
		return writeObject(b, x, indent, level)
	case []any:
		return writeArray(b, x, indent, level)
	default:
		return fmt.Errorf("cannot encode %T", v)
	}
	return nil
}

func writeString(b *bytes.Buffer, s string) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return err
	}
	b.Write(bytes.TrimRight(buf.Bytes(), "\n"))
	return nil
}

func newline(b *bytes.Buffer, indent string, level int) {
	if indent == "" {
		return
	}
	b.WriteByte('\n')
	for range level {
		b.WriteString(indent)
	}
}

func writeObject(b *bytes.Buffer, o *object, indent string, level int) error {
	if len(o.keys) == 0 {
		b.WriteString("{}")
		return nil
	}
	b.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		newline(b, indent, level+1)
		if err := writeString(b, key); err != nil {
			return err
		}
		b.WriteByte(':')
		if indent != "" {
			b.WriteByte(' ')
		}
		if err := writeValue(b, o.vals[key], indent, level+1); err != nil {
			return err
		}
	}
	newline(b, indent, level)
	b.WriteByte('}')
	return nil
}

func writeArray(b *bytes.Buffer, a []any, indent string, level int) error {
	if len(a) == 0 {
		b.WriteString("[]")
		return nil
	}
	b.WriteByte('[')
	for i, v := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		newline(b, indent, level+1)
		if err := writeValue(b, v, indent, level+1); err != nil {
			return err
		}
	}
	newline(b, indent, level)
	b.WriteByte(']')
	return nil
}
