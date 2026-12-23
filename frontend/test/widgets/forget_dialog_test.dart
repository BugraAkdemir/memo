import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/memory/forget_dialog.dart';

MemorySearchResult _row(String id, String text) => MemorySearchResult(
      id: id,
      content: text,
      similarity: 0,
      timestamp: '2026-12-01T10:00:00Z',
      userMsg: text,
      assistMsg: '',
      matchType: '',
    );

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  final facts = [_row('f1', 'Ali is my brother'), _row('f2', 'Ali lives in Izmir')];
  final chats = [_row('c1', 'call Ali tomorrow')];
  List<String>? deleted;
  String? askedChatId;

  @override
  Future<ConversationMemoriesPage> searchMemoriesToForget(
    String words, {
    String? chatId,
    bool chats = false,
    int limit = 100,
  }) async {
    askedChatId = chatId;
    final rows = chats ? this.chats : facts;
    return ConversationMemoriesPage(
      results: rows.take(limit).toList(),
      total: rows.length,
    );
  }

  @override
  Future<int> deleteMemoriesByIds(List<String> ids) async {
    deleted = ids;
    return ids.length;
  }
}

Future<(_Api, List<Object?>)> _open(WidgetTester tester) async {
  tester.view.physicalSize = const Size(360, 720);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final api = _Api();
  final results = <Object?>[];
  await tester.pumpWidget(
    ProviderScope(
      overrides: [apiClientProvider.overrideWithValue(api)],
      child: MaterialApp(
        home: Builder(
          builder: (context) => Scaffold(
            body: TextButton(
              onPressed: () async => results.add(
                await showDialog<List<String>>(
                  context: context,
                  builder: (_) => const ForgetDialog(words: 'Ali', chatId: 'chat-1'),
                ),
              ),
              child: const Icon(Icons.delete),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.tap(find.byIcon(Icons.delete));
  await tester.pumpAndSettle();
  return (api, results);
}

void main() {
  for (final locale in MemoLocale.values) {
    testWidgets('lists what matches and deletes only what stays ticked ($locale)', (tester) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      final (api, results) = await _open(tester);

      expect(api.askedChatId, 'chat-1');
      expect(find.text('Ali is my brother'), findsOneWidget);
      expect(find.text('Ali lives in Izmir'), findsOneWidget);
      expect(api.deleted, isNull);

      // Keep one of the two.
      await tester.tap(find.text('Ali is my brother'));
      await tester.pumpAndSettle();
      await tester.tap(find.text(L10n.t('memory_delete_selected_btn', {'n': '1'})));
      await tester.pumpAndSettle();
      expect(api.deleted, ['f2']);
      expect(results, [
        ['f2'],
      ]);
    });
  }

  testWidgets('old chat messages are shown on request and not ticked', (tester) async {
    L10n.setLocale(MemoLocale.en);
    final (api, results) = await _open(tester);
    expect(find.text('call Ali tomorrow'), findsNothing);
    await tester.tap(find.text(L10n.t('forget_show_chats', {'n': '1'})));
    await tester.pumpAndSettle();
    expect(find.text('call Ali tomorrow'), findsOneWidget);
    expect(find.text(L10n.t('memory_delete_selected_btn', {'n': '2'})), findsOneWidget);

    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(api.deleted, isNull);
    expect(results, [null]);
  });
}
