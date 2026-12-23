// SPDX-License-Identifier: AGPL-3.0-or-later

package gguf

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// ggufBuilder assembles a minimal synthetic GGUF byte stream for tests —
// real GGUF files are gigabytes, but Read only ever reads the header +
// metadata section, so a hand-built few-KB stream exercises the exact same
// code path.
type ggufBuilder struct {
	buf     bytes.Buffer
	kvCount uint64
	kvBuf   bytes.Buffer
}

func newGGUFBuilder(version uint32) *ggufBuilder {
	b := &ggufBuilder{}
	binary.Write(&b.buf, binary.LittleEndian, magic)
	binary.Write(&b.buf, binary.LittleEndian, version)
	binary.Write(&b.buf, binary.LittleEndian, uint64(0)) // tensor_count, unused by Read
	return b
}

func (b *ggufBuilder) writeString(s string) {
	binary.Write(&b.kvBuf, binary.LittleEndian, uint64(len(s)))
	b.kvBuf.WriteString(s)
}

func (b *ggufBuilder) kvString(key, val string) {
	b.writeString(key)
	binary.Write(&b.kvBuf, binary.LittleEndian, uint32(typeString))
	b.writeString(val)
	b.kvCount++
}

func (b *ggufBuilder) kvUint32(key string, val uint32) {
	b.writeString(key)
	binary.Write(&b.kvBuf, binary.LittleEndian, uint32(typeUint32))
	binary.Write(&b.kvBuf, binary.LittleEndian, val)
	b.kvCount++
}

// kvStringArray writes an ARRAY-of-STRING value, exercising the same skip
// path a model's (often huge) tokenizer vocabulary takes in a real file.
func (b *ggufBuilder) kvStringArray(key string, vals []string) {
	b.writeString(key)
	binary.Write(&b.kvBuf, binary.LittleEndian, uint32(typeArray))
	binary.Write(&b.kvBuf, binary.LittleEndian, uint32(typeString))
	binary.Write(&b.kvBuf, binary.LittleEndian, uint64(len(vals)))
	for _, v := range vals {
		b.writeString(v)
	}
	b.kvCount++
}

// kvUint32Array writes an ARRAY-of-UINT32 value, exercising the bulk-skip
// path for fixed-size array elements.
func (b *ggufBuilder) kvUint32Array(key string, vals []uint32) {
	b.writeString(key)
	binary.Write(&b.kvBuf, binary.LittleEndian, uint32(typeArray))
	binary.Write(&b.kvBuf, binary.LittleEndian, uint32(typeUint32))
	binary.Write(&b.kvBuf, binary.LittleEndian, uint64(len(vals)))
	for _, v := range vals {
		binary.Write(&b.kvBuf, binary.LittleEndian, v)
	}
	b.kvCount++
}

// writeToTempFile finalizes the stream (header + kv_count + kv pairs) and
// writes it to a temp file, returning its path.
func (b *ggufBuilder) writeToTempFile(t *testing.T) string {
	t.Helper()
	binary.Write(&b.buf, binary.LittleEndian, b.kvCount)
	b.buf.Write(b.kvBuf.Bytes())

	path := filepath.Join(t.TempDir(), "model.gguf")
	if err := os.WriteFile(path, b.buf.Bytes(), 0644); err != nil {
		t.Fatalf("write temp gguf: %v", err)
	}
	return path
}

func TestRead_FindsArchSpecificContextLength(t *testing.T) {
	b := newGGUFBuilder(3)
	b.kvString("general.architecture", "llama")
	b.kvUint32("llama.context_length", 131072)
	// A realistic vocabulary array sitting between the two keys that
	// matter, exercising the array-skip path so it can't desync the reader.
	b.kvStringArray("tokenizer.ggml.tokens", []string{"<s>", "</s>", "hello", "world"})
	b.kvUint32Array("tokenizer.ggml.token_type", []uint32{1, 1, 2, 2})
	path := b.writeToTempFile(t)

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.ContextLength != 131072 {
		t.Errorf("ContextLength = %d, want 131072", got.ContextLength)
	}
}

func TestRead_ContextLengthFallsBackToSuffixScanWhenArchKeyMismatched(t *testing.T) {
	b := newGGUFBuilder(3)
	// architecture string that doesn't match its own context_length key —
	// e.g. a custom finetune conversion; the suffix-scan fallback must still
	// find it.
	b.kvString("general.architecture", "some-custom-arch")
	b.kvUint32("mistral.context_length", 32768)
	path := b.writeToTempFile(t)

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.ContextLength != 32768 {
		t.Errorf("ContextLength = %d, want 32768 via suffix-scan fallback", got.ContextLength)
	}
}

func TestRead_ContextLengthZeroNotErrorWhenKeyMissing(t *testing.T) {
	b := newGGUFBuilder(3)
	b.kvString("general.architecture", "llama")
	b.kvString("general.name", "some model with no context_length key at all")
	path := b.writeToTempFile(t)

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read returned an error for a merely-incomplete file: %v", err)
	}
	if got.ContextLength != 0 {
		t.Errorf("ContextLength = %d, want 0 (unknown, not an error)", got.ContextLength)
	}
}

// TestRead_SupportsToolsFromChatTemplate is the core of this package's
// tool-calling detection: a model's own embedded chat template (the exact
// Jinja llama.cpp itself formats the conversation with) referencing
// "tool_calls" is the model's own declared behavior — not a guess based on
// its name or family, unlike the filename-family heuristics this reader
// replaces in the Flutter clients.
func TestRead_SupportsToolsFromChatTemplate(t *testing.T) {
	b := newGGUFBuilder(3)
	b.kvString("general.architecture", "qwen2")
	b.kvString("tokenizer.chat_template", `{%- if tools %}{{ message.tool_calls }}{%- endif %}`)
	path := b.writeToTempFile(t)

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !got.SupportsTools {
		t.Error("SupportsTools = false, want true for a chat template that references tool_calls")
	}
}

// TestRead_SupportsToolsFalseForPlainChatTemplate covers the common case: a
// model whose chat template never mentions tool calling at all must not be
// flagged as supporting it.
func TestRead_SupportsToolsFalseForPlainChatTemplate(t *testing.T) {
	b := newGGUFBuilder(3)
	b.kvString("general.architecture", "llama")
	b.kvString("tokenizer.chat_template", `{% for message in messages %}{{ message.content }}{% endfor %}`)
	path := b.writeToTempFile(t)

	got, err := Read(path)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.SupportsTools {
		t.Error("SupportsTools = true, want false for a chat template with no tool-calling reference")
	}
}

// The figures are Qwen 3 4B's own: 36 layers, 8 of 32 heads for the cache, 128
// values each for key and value (NOT embedding_length / head_count = 80).
func TestRead_KVBytesPerToken(t *testing.T) {
	b := newGGUFBuilder(3)
	b.kvString("general.architecture", "qwen3")
	b.kvUint32("qwen3.block_count", 36)
	b.kvUint32("qwen3.embedding_length", 2560)
	b.kvUint32("qwen3.attention.head_count", 32)
	b.kvUint32("qwen3.attention.head_count_kv", 8)
	b.kvUint32("qwen3.attention.key_length", 128)
	b.kvUint32("qwen3.attention.value_length", 128)
	m, err := Read(b.writeToTempFile(t))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if want := int64(36 * 8 * 256 * 2); m.KVBytesPerToken != want {
		t.Errorf("KVBytesPerToken = %d, want %d", m.KVBytesPerToken, want)
	}

	// No explicit sizes and one head figure per layer: the full attention shape.
	b = newGGUFBuilder(3)
	b.kvString("general.architecture", "llama")
	b.kvUint32("llama.block_count", 2)
	b.kvUint32("llama.embedding_length", 64)
	b.kvUint32("llama.attention.head_count", 4)
	b.kvUint32Array("llama.attention.head_count_kv", []uint32{2, 4})
	m, err = Read(b.writeToTempFile(t))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if want := int64(2 * 4 * 32 * 2); m.KVBytesPerToken != want {
		t.Errorf("KVBytesPerToken = %d, want %d", m.KVBytesPerToken, want)
	}

	b = newGGUFBuilder(3)
	b.kvString("general.architecture", "mystery")
	m, err = Read(b.writeToTempFile(t))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if m.KVBytesPerToken != 0 {
		t.Errorf("KVBytesPerToken = %d for a file that does not say, want 0", m.KVBytesPerToken)
	}
}

func TestRead_ErrorsOnBadMagic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-model.gguf")
	if err := os.WriteFile(path, []byte("not a gguf file at all"), 0644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	if _, err := Read(path); err == nil {
		t.Error("Read = nil error, want an error for a non-GGUF file")
	}
}

func TestRead_ErrorsOnMissingFile(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), "does-not-exist.gguf")); err == nil {
		t.Error("Read = nil error, want an error for a missing file")
	}
}
