package config

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// remoteAccessSection is the part of the settings SetKey refuses. Several of
// its fields need more than a raw value: a password hash must come from
// hashing, the device list is a list of hashes, the auth mode decides who gets
// in. `memo remote` and Settings > Remote access validate them.
const remoteAccessSection = "remote_access"

// KeyError says that a dotted settings key or its value is not usable. The
// text is for the person who typed it, in both languages like the rest of the
// command line.
type KeyError struct{ msg string }

func (e *KeyError) Error() string { return e.msg }

func keyErrorf(format string, args ...any) error {
	return &KeyError{msg: fmt.Sprintf(format, args...)}
}

// IsRemoteAccessKey reports whether key belongs to the section that has its
// own commands.
func IsRemoteAccessKey(key string) bool {
	return key == remoteAccessSection || strings.HasPrefix(key, remoteAccessSection+".")
}

// SetKey changes the one setting named by key, in the dotted spelling of
// config.yaml ("llama.port"), to raw read as that setting's own type. Nothing
// else in cfg is touched, so it can be applied to the settings a running
// backend is using. Saving is the caller's job; Save corrects a value that is
// out of range, so read the result back with KeyValue afterwards.
func SetKey(cfg *AppConfig, key, raw string) error {
	if IsRemoteAccessKey(key) {
		return keyErrorf("'%s' altındaki anahtarlar için `memo remote` kullan / use `memo remote` for keys under '%s'", remoteAccessSection, remoteAccessSection)
	}
	leaf, err := findKey(cfg, key)
	if err != nil {
		return err
	}
	switch leaf.Kind() {
	case reflect.String:
		leaf.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return keyErrorf("'%s' true ya da false olmalı / '%s' must be true or false", key, key)
		}
		leaf.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, leaf.Type().Bits())
		if err != nil {
			return keyErrorf("'%s' tam sayı olmalı / '%s' must be a whole number", key, key)
		}
		leaf.SetInt(n)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(raw, leaf.Type().Bits())
		if err != nil {
			return keyErrorf("'%s' bir sayı olmalı / '%s' must be a number", key, key)
		}
		leaf.SetFloat(f)
	default:
		return keyErrorf("'%s' tek bir değer değil, bu komutla değiştirilemez / '%s' is not a single value and cannot be changed with this command", key, key)
	}
	return nil
}

// KeyValue returns the setting named by key as text.
func KeyValue(cfg *AppConfig, key string) (string, error) {
	leaf, err := findKey(cfg, key)
	if err != nil {
		return "", err
	}
	return fmt.Sprint(leaf.Interface()), nil
}

// findKey walks cfg by the names used in config.yaml and returns the field.
func findKey(cfg *AppConfig, key string) (reflect.Value, error) {
	cur := reflect.ValueOf(cfg).Elem()
	parts := strings.Split(key, ".")
	for i, part := range parts {
		if cur.Kind() != reflect.Struct {
			parent := strings.Join(parts[:i], ".")
			return reflect.Value{}, keyErrorf("'%s' bir bölüm değil / '%s' is not a section", parent, parent)
		}
		next, ok := fieldByYAMLName(cur, part)
		if !ok {
			return reflect.Value{}, keyErrorf("bilinmeyen anahtar / unknown key: %s", strings.Join(parts[:i+1], "."))
		}
		cur = next
	}
	if cur.Kind() == reflect.Struct {
		return reflect.Value{}, keyErrorf("'%s' tek bir değer değil, bir bölüm / '%s' is a section, not a single value", key, key)
	}
	return cur, nil
}

// fieldByYAMLName finds the field yaml.v3 writes under name: the first part of
// the yaml tag, or the field name in lower case without one.
func fieldByYAMLName(v reflect.Value, name string) (reflect.Value, bool) {
	for i := 0; i < v.NumField(); i++ {
		f := v.Type().Field(i)
		if !f.IsExported() {
			continue
		}
		tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if tag == "-" {
			continue
		}
		if tag == "" {
			tag = strings.ToLower(f.Name)
		}
		if tag == name {
			return v.Field(i), true
		}
	}
	return reflect.Value{}, false
}
