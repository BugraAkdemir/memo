const _plainLetters = {
  'İ': 'i', 'I': 'i', 'ı': 'i',
  'Ş': 's', 'ş': 's',
  'Ğ': 'g', 'ğ': 'g',
  'Ç': 'c', 'ç': 'c',
  'Ö': 'o', 'ö': 'o',
  'Ü': 'u', 'ü': 'u',
  'Â': 'a', 'â': 'a',
  'Î': 'i', 'î': 'i',
  'Û': 'u', 'û': 'u',
};

/// Lower case without the accents of Turkish letters, so that "hafiza",
/// "HAFIZA" and "Hafıza" are the same word to a search box. toLowerCase alone
/// turns "İ" into two characters and "I" into the wrong one.
String foldForSearch(String text) {
  final out = StringBuffer();
  for (final rune in text.runes) {
    final ch = String.fromCharCode(rune);
    out.write(_plainLetters[ch] ?? ch.toLowerCase());
  }
  return out.toString();
}

final _betweenWords = RegExp(r'[\s,.;:/()&\-]+');

List<String> _words(String text) => [
      for (final w in foldForSearch(text).split(_betweenWords))
        if (w.isNotEmpty) w,
    ];

/// Whether every word of [query] begins some word of [text]: "google giriş"
/// finds "Google ile giriş", "ses" does not find "adres".
bool matchesWordStarts(String text, String query) {
  final wanted = _words(query);
  if (wanted.isEmpty) return false;
  final have = _words(text);
  return wanted.every((q) => have.any((w) => w.startsWith(q)));
}
