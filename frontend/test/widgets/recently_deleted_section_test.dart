import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/memory_lifecycle.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/memory/recently_deleted_section.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  final items = [
    const DeletedMemory(
      id: 'a',
      content: 'User lives in Ankara',
      deletedAt: '2026-12-01T10:00:00Z',
      reason: 'replaced',
      replacedBy: 'User lives in Istanbul',
    ),
    const DeletedMemory(
      id: 'b',
      content: '[t] User: my secret\nAssistant: ok',
      userMsg: 'my secret',
      deletedAt: '2026-12-02T10:00:00Z',
      reason: 'user',
    ),
  ];

  @override
  Future<DeletedMemoriesPage> listDeletedMemories({
    int limit = 50,
    int offset = 0,
  }) async => DeletedMemoriesPage(results: [...items], total: items.length);

  @override
  Future<int> restoreMemories(List<String> ids) async {
    items.removeWhere((m) => ids.contains(m.id));
    return ids.length;
  }

  @override
  Future<int> purgeDeletedMemories(List<String> ids) async {
    items.removeWhere((m) => ids.contains(m.id));
    return ids.length;
  }
}

void main() {
  for (final locale in MemoLocale.values) {
    testWidgets('restores one and deletes one for good ($locale)', (
      tester,
    ) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      tester.view.physicalSize = const Size(360, 1200);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final api = _Api();
      var restored = 0;
      await tester.pumpWidget(
        ProviderScope(
          overrides: [apiClientProvider.overrideWithValue(api)],
          child: MaterialApp(
            home: Scaffold(
              body: SingleChildScrollView(
                child: RecentlyDeletedSection(onRestored: () => restored++),
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('User lives in Ankara'), findsOneWidget);
      expect(
        find.text(
          L10n.t('memory_deleted_replaced_by', {
            'text': 'User lives in Istanbul',
          }),
        ),
        findsOneWidget,
      );
      // A chat turn shows what the person said, not the stored transcript.
      expect(find.text('my secret'), findsOneWidget);

      await tester.tap(find.text(L10n.t('memory_restore_btn')).first);
      await tester.pumpAndSettle();
      expect(restored, 1);
      expect(find.text('User lives in Ankara'), findsNothing);

      await tester.tap(find.text(L10n.t('memory_purge_btn')));
      await tester.pumpAndSettle();
      expect(find.text(L10n.t('memory_purge_title')), findsOneWidget);
      // "For good" is not the whole truth: Memo copies the data every day.
      expect(find.textContaining(L10n.t('backup')), findsOneWidget);
      await tester.tap(find.text(L10n.t('memory_purge_btn')).last);
      await tester.pumpAndSettle();
      expect(api.items, isEmpty);
      expect(find.text(L10n.t('memory_deleted_empty')), findsOneWidget);
    });
  }
}
