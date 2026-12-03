import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/memory/memory_notes_card.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  int syncs = 0;
  String? vault;

  @override
  Future<List<Map<String, dynamic>>> getMemoryNotesPools() async => [
    {'name': 'General memory', 'project_id': '', 'dir': '/home/u/.memo/data/memory/notes'},
    {'name': 'memo', 'project_id': 'p1', 'dir': '/home/u/memo/.memo/memory'},
  ];

  @override
  Future<Map<String, dynamic>> syncMemoryNotes() async {
    syncs++;
    return {'imported': 1, 'updated': 2, 'moved': 0, 'retired': 0, 'exported': 3, 'removed': 0};
  }

  @override
  Future<List<Map<String, dynamic>>> linkMemoryNotesVault(String v) async {
    vault = v;
    return [
      {'pool': 'General memory', 'status': 'created'},
      {'pool': 'memo', 'status': 'a different folder already exists there; left alone'},
    ];
  }
}

void main() {
  setUp(() => L10n.setLocale(MemoLocale.en));

  testWidgets('lists the note folders, syncs and links a vault', (tester) async {
    tester.view.physicalSize = const Size(1200, 1600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final api = _Api();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [apiClientProvider.overrideWithValue(api)],
        child: const MaterialApp(home: Scaffold(body: MemoryNotesCard())),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('/home/u/memo/.memo/memory'), findsOneWidget);
    expect(find.text('Memory notes (Markdown)'), findsOneWidget);

    await tester.tap(find.byKey(const Key('memory_notes_sync')));
    await tester.pumpAndSettle();
    expect(api.syncs, 1);
    expect(find.text('Took 3 changes from the notes, wrote 3 to the notes.'), findsOneWidget);

    await tester.enterText(find.byKey(const Key('memory_notes_vault')), '/home/u/Vault');
    await tester.tap(find.byKey(const Key('memory_notes_link')));
    await tester.pumpAndSettle();
    expect(api.vault, '/home/u/Vault');
    expect(find.textContaining('1 folders show up in the vault'), findsOneWidget);
    expect(find.textContaining('memo: a different folder already exists there'), findsOneWidget);
  });

  test('both languages have every memory notes string', () {
    for (final locale in [MemoLocale.en, MemoLocale.tr]) {
      L10n.setLocale(locale);
      for (final k in [
        'memory_notes_title', 'memory_notes_desc', 'memory_notes_sync', 'memory_notes_synced',
        'memory_notes_vault_hint', 'memory_notes_vault_link', 'memory_notes_linked', 'mcp_memory_all',
      ]) {
        expect(L10n.t(k), isNot(k), reason: '$locale $k');
      }
    }
  });
}
