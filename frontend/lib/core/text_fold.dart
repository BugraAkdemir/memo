const _foldedLetters = {
  'İ': 'i', 'I': 'i', 'ı': 'i',
  'Ş': 's', 'ş': 's',
  'Ğ': 'g', 'ğ': 'g',
  'Ü': 'u', 'ü': 'u',
  'Ö': 'o', 'ö': 'o',
  'Ç': 'c', 'ç': 'c',
};

/// Makes text comparable for a search: capitals and Turkish letters do not
/// matter, so "sifre" finds "Şifre". Every character stays one character, so a
/// position in the result is the same position in [text]. The server searches
/// messages the same way (internal/sessions/find.go).
String foldLetters(String text) {
  final out = StringBuffer();
  for (var i = 0; i < text.length; i++) {
    final char = text[i];
    final lower = _foldedLetters[char] ?? char.toLowerCase();
    out.write(lower.length == 1 ? lower : char);
  }
  return out.toString();
}
