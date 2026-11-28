package assistanthelp

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

var errInvalidInput = errors.New("invalid assistant request")

// encoding/json accepts duplicate and case-insensitive keys and replaces invalid
// Unicode. Check the bounded wire representation before decoding the typed DTO.
func readAssistantJSON(w http.ResponseWriter, r *http.Request, target any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 48<<10))
	if err != nil || !utf8.Valid(raw) || !validEscapes(raw) {
		return errInvalidInput
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := checkJSONValue(decoder, reflect.TypeOf(target).Elem(), 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errInvalidInput
	}
	return json.Unmarshal(raw, target)
}

func validEscapes(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if i >= len(raw) {
			return false
		}
		if raw[i] != 'u' {
			continue
		}
		if i+4 >= len(raw) {
			return false
		}
		value, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil {
			return false
		}
		i += 4
		if value < 0xd800 || value > 0xdfff {
			continue
		}
		if value >= 0xdc00 || i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

func checkJSONValue(d *json.Decoder, typ reflect.Type, depth int) error {
	if depth > 5 {
		return errInvalidInput
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token == nil {
		if depth > 0 && (typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice) {
			return nil
		}
		return errInvalidInput
	}
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.Struct:
		if token != json.Delim('{') {
			return errInvalidInput
		}
		return checkJSONObject(d, typ, depth)
	case reflect.Slice:
		if token != json.Delim('[') {
			return errInvalidInput
		}
		for d.More() {
			if err = checkJSONValue(d, typ.Elem(), depth+1); err != nil {
				return err
			}
		}
		token, err = d.Token()
		if err != nil || token != json.Delim(']') {
			return errInvalidInput
		}
	default:
		if _, ok := token.(json.Delim); ok {
			return errInvalidInput
		}
	}
	return nil
}

func checkJSONObject(d *json.Decoder, typ reflect.Type, depth int) error {
	seen := map[string]bool{}
	for d.More() {
		field, err := d.Token()
		key, ok := field.(string)
		if err != nil || !ok || seen[key] {
			return errInvalidInput
		}
		seen[key] = true
		f, ok := typ.FieldByNameFunc(func(name string) bool {
			f, _ := typ.FieldByName(name)
			return f.IsExported() && strings.Split(f.Tag.Get("json"), ",")[0] == key && key != ""
		})
		if !ok {
			return errInvalidInput
		}
		if err = checkJSONValue(d, f.Type, depth+1); err != nil {
			return err
		}
	}
	if typ == reflect.TypeFor[CoverageInput]() && (!seen["total_kopecks"] || !seen["required_now_kopecks"] || !seen["own_funds_kopecks"]) {
		return errInvalidInput
	}
	token, err := d.Token()
	if err != nil || token != json.Delim('}') {
		return errInvalidInput
	}
	return nil
}

func validContextID(id string) bool {
	if len(id) != 64 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}
