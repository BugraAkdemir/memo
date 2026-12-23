import 'dart:io';

import 'package:flutter_test/flutter_test.dart';

/// Turkish text written straight into the code shows up in the English app.
/// It came back several times ("Hafıza durumu değiştirilemedi" in every
/// language), and a review does not catch it reliably. Everything a person
/// reads belongs into core/l10n.dart.
///
/// What is allowed here is Turkish that is data and not a message: words the
/// person may type, values the backend expects, names of months.
const _allowed = <String, List<String>>{
  'lib/widgets/chat_input.dart': ['devam', 'sürdür'],
  'lib/widgets/proactive_suggestion_banner.dart': ['artık yapmıyorum', 'şimdi değil'],
  'lib/widgets/mail/mail_format.dart': ['Şub', 'Ağu'],
  'lib/providers/skill_provider.dart': ['İ'],
  'lib/screens/tasks_screen.dart': ['planlayıcı'],
  'lib/screens/task_detail_screen.dart': ['planlayıcı'],
  'lib/widgets/new_task_list_dialog.dart': ['planlayıcı'],
  'lib/widgets/settings/tabs/memory_tab.dart': ['[İIı]'], // letters to fold
  'lib/providers/chat_provider.dart': [
    'kullanım hakkı sona', // recognizes the backend's own sentence
    // Still to be moved to l10n.dart.
    'Mesaj gönderilemedi',
    'Dosya gönderilemedi',
    'Gizli mod değiştirilemedi',
  ],
  'lib/providers/recording_provider.dart': [
    // Still to be moved to l10n.dart.
    'Kayıt başlatılamadı',
    'Ses metne dönüştürülemedi',
  ],
};

final _literal = RegExp(
  r"'(?:\\.|[^'\\])*'"
  r'|"(?:\\.|[^"\\])*"',
);
final _turkish = RegExp('[ğüşıİĞÜŞçÇöÖ]');
final _comment = RegExp(r'(^|\s)//.*$');

void main() {
  test('no Turkish message is written into the code', () {
    final found = <String>[];
    for (final dir in ['lib/providers', 'lib/widgets', 'lib/screens']) {
      final files = Directory(dir)
          .listSync(recursive: true)
          .whereType<File>()
          .where((f) => f.path.endsWith('.dart'));
      for (final file in files) {
        final path = file.path.replaceAll('\\', '/');
        final allowed = _allowed[path] ?? const <String>[];
        final lines = file.readAsLinesSync();
        for (var i = 0; i < lines.length; i++) {
          final code = lines[i].replaceFirst(_comment, '');
          for (final m in _literal.allMatches(code)) {
            final text = m.group(0)!;
            if (!_turkish.hasMatch(text) || allowed.any(text.contains)) continue;
            found.add('$path:${i + 1}: $text');
          }
        }
      }
    }
    expect(found, isEmpty, reason: 'use L10n.t(...) for:\n${found.join('\n')}');
  });
}
