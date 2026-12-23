import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/gpu_info.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/memory/learned_section.dart';
import 'package:memo_flutter/widgets/memory/memory_storage_cards.dart';
import 'package:memo_flutter/widgets/settings/tabs/memory_tab.dart';

MemorySearchResult _fact(String id, String text, {String project = ''}) =>
    MemorySearchResult.fromJson({
      'id': id,
      'content': text,
      'timestamp': '2026-12-01T10:00:00Z',
      'project_id': project,
      'project_name': project,
    });

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  bool learnFails = false;
  bool projectGone = false;
  bool? learn;
  final undone = <String>[];
  final cleared = <String>[];
  List<MemorySearchResult> learned = [_fact('l1', 'User has a cat')];

  @override
  Future<bool> getMemoryEnabled() async => true;

  @override
  Future<Map<String, dynamic>> getMemorySettings() async => {
    'top_k': 5,
    'min_similarity': 0.25,
    'auto_fact_extraction': true,
  };

  @override
  Future<List<MemorySearchResult>> getKnownFacts() async => [
    _fact('a', 'Köpeğimin adı Zeytin'),
    _fact('b', 'ISPARTA\'da doğdu'),
    if (!projectGone)
      _fact('c', 'Deploys with make release', project: 'shop'),
  ];

  @override
  Future<ConversationMemoriesPage> listConversationMemories({
    int limit = 50,
    int offset = 0,
  }) async => ConversationMemoriesPage.fromJson(const {
    'results': <Map<String, dynamic>>[],
    'total': 0,
  });

  @override
  Future<MemoryStats> getMemoryStats() async =>
      MemoryStats.fromJson(const {'count': 40, 'explicit_count': 3});

  @override
  Future<void> setFactLearning(bool on) async {
    if (learnFails) throw Exception('down');
    learn = on;
  }

  @override
  Future<List<MemorySearchResult>> listLearnedFacts({int limit = 20}) async =>
      learned;

  @override
  Future<bool> undoLearnedFact(String id) async {
    undone.add(id);
    learned = [];
    return true;
  }

  @override
  Future<void> clearAllMemory() async => cleared.add('all');

  @override
  Future<void> clearMemoryHistory() async => cleared.add('history');
}

Future<void> _pump(WidgetTester tester, _Api api, Widget child) async {
  tester.view.physicalSize = const Size(420, 1400);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        authGateProvider.overrideWith(
          (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
        ),
      ],
      child: MaterialApp(home: Scaffold(body: child)),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  for (final locale in MemoLocale.values) {
    testWidgets('opens on the facts, searchable and by project ($locale)', (
      tester,
    ) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      await _pump(tester, _Api(), const MemoryTab());

      expect(find.text('Köpeğimin adı Zeytin'), findsOneWidget);
      expect(find.text('Deploys with make release'), findsOneWidget);

      await tester.tap(find.text(L10n.t('memory_filter_general')));
      await tester.pumpAndSettle();
      expect(find.text('Deploys with make release'), findsNothing);
      await tester.tap(find.text(L10n.t('memory_filter_all')));
      await tester.pumpAndSettle();

      // Every Turkish i is the same letter.
      await tester.enterText(find.byType(TextField).first, 'ısparta');
      await tester.pumpAndSettle();
      expect(find.text('ISPARTA\'da doğdu'), findsOneWidget);
      expect(find.text('Köpeğimin adı Zeytin'), findsNothing);
      await tester.enterText(find.byType(TextField).first, 'nothing like it');
      await tester.pumpAndSettle();
      expect(find.text(L10n.t('memory_facts_no_match')), findsOneWidget);
    });
  }

  testWidgets('a filter drops the ticks of rows that leave the screen', (
    tester,
  ) async {
    await _pump(tester, _Api(), const MemoryTab());
    await tester.tap(find.byType(Checkbox).first);
    await tester.pumpAndSettle();
    expect(
      find.text(L10n.t('memory_selection_count', {'n': '1'})),
      findsOneWidget,
    );
    await tester.enterText(find.byType(TextField).first, 'deploys');
    await tester.pumpAndSettle();
    expect(
      find.text(L10n.t('memory_selection_count', {'n': '1'})),
      findsNothing,
    );
  });

  testWidgets('a filter on a project without facts left shows all again', (
    tester,
  ) async {
    final api = _Api();
    await _pump(tester, api, const MemoryTab());
    await tester.tap(find.widgetWithText(ChoiceChip, 'shop'));
    await tester.pumpAndSettle();
    expect(find.text('Köpeğimin adı Zeytin'), findsNothing);
    api.projectGone = true;
    await tester.tap(find.text(L10n.t('memory_known_facts_refresh_btn')));
    await tester.pumpAndSettle();
    expect(find.text('Köpeğimin adı Zeytin'), findsOneWidget);
  });

  testWidgets('learning can be switched off, and goes back when that fails', (
    tester,
  ) async {
    final api = _Api();
    await _pump(tester, api, const MemoryTab());
    Switch learn() => tester.widget<Switch>(find.byType(Switch).at(1));
    expect(learn().value, isTrue);
    await tester.tap(find.byType(Switch).at(1));
    await tester.pumpAndSettle();
    expect(api.learn, isFalse);
    expect(learn().value, isFalse);

    api.learnFails = true;
    await tester.tap(find.byType(Switch).at(1));
    await tester.pumpAndSettle();
    expect(learn().value, isFalse);
  });

  testWidgets('what Memo learned can be undone', (tester) async {
    final api = _Api();
    var changed = 0;
    await _pump(
      tester,
      api,
      SingleChildScrollView(child: LearnedSection(onChanged: () => changed++)),
    );
    expect(find.text('User has a cat'), findsOneWidget);
    await tester.tap(find.text(L10n.t('memory_learned_undo')));
    await tester.pumpAndSettle();
    expect(api.undone, ['l1']);
    expect(changed, 1);
    expect(find.text(L10n.t('memory_learned_empty')), findsOneWidget);
  });

  for (final locale in MemoLocale.values) {
    testWidgets('"for good" says that the daily copies may still hold it ($locale)', (
      tester,
    ) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      final api = _Api();
      await _pump(tester, api, ClearMemoryCard(stats: await api.getMemoryStats()));
      final copies = find.textContaining(L10n.t('backup'));
      expect(copies, findsNothing);

      await tester.tap(find.byIcon(Icons.delete_sweep));
      await tester.pumpAndSettle();
      expect(copies, findsOneWidget);
      await tester.tap(find.text(L10n.t('memory_clear_everything')));
      await tester.pumpAndSettle();
      expect(copies, findsOneWidget);
    });
  }

  testWidgets('clearing asks what, and twice before everything goes', (
    tester,
  ) async {
    final api = _Api();
    await _pump(
      tester,
      api,
      ClearMemoryCard(stats: await api.getMemoryStats()),
    );
    Future<void> open() async {
      await tester.tap(find.byIcon(Icons.delete_sweep));
      await tester.pumpAndSettle();
    }

    await open();
    await tester.tap(find.text(L10n.t('memory_clear_history')));
    await tester.pumpAndSettle();
    expect(api.cleared, ['history']);

    await open();
    await tester.tap(find.text(L10n.t('memory_clear_everything')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('cancel')));
    await tester.pumpAndSettle();
    expect(api.cleared, ['history']);

    await open();
    await tester.tap(find.text(L10n.t('memory_clear_everything')));
    await tester.pumpAndSettle();
    await tester.tap(find.text(L10n.t('delete')));
    await tester.pumpAndSettle();
    expect(api.cleared, ['history', 'all']);
  });
}
