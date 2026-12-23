import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/dream.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/widgets/settings/tabs/dream_tab.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://memo.test');

  DreamRunResult next = const DreamRunResult(ran: false, before: 5, after: 5);
  List<TidyRun> runs = const [];
  String? undone;

  @override
  Future<Map<String, dynamic>> getMemorySettings() async => {
    'dream_enabled': true,
    'dream_initial_delay_minutes': 5,
    'dream_interval_hours': 24,
  };

  @override
  Future<DreamRunResult> runDreamNow() async {
    if (next.ran) {
      runs = const [
        TidyRun(
          id: 'dream_1',
          at: '2026-12-01T10:00:00Z',
          changes: [
            TidyChange(
              from: ['Dog is named Zeytin', 'Has a dog called Zeytin'],
              into: 'Has a dog named Zeytin',
            ),
          ],
        ),
      ];
    }
    return next;
  }

  @override
  Future<List<TidyRun>> listDreamRuns() async => runs;

  @override
  Future<int> undoDreamRun(String id) async {
    undone = id;
    runs = const [];
    return 2;
  }
}

void main() {
  for (final locale in MemoLocale.values) {
    testWidgets('shows what a run merged and undoes it ($locale)', (tester) async {
      L10n.setLocale(locale);
      addTearDown(() => L10n.setLocale(MemoLocale.en));
      tester.view.physicalSize = const Size(600, 2000);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final api = _Api();
      await tester.pumpWidget(
        ProviderScope(
          overrides: [
            apiClientProvider.overrideWithValue(api),
            authGateProvider.overrideWith(
              (ref) => Stream.value(const AuthGateInfo(AuthGateState.ok)),
            ),
          ],
          child: const MaterialApp(home: Scaffold(body: DreamTab())),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text(L10n.t('dream_runs_title')), findsNothing);

      // Nothing to merge is said as such, not as "not enough facts".
      await tester.tap(find.text(L10n.t('dream_run_now_btn')));
      await tester.pumpAndSettle();
      expect(find.text(L10n.t('dream_run_result_nothing')), findsOneWidget);

      api.next = const DreamRunResult(ran: false, before: 5, after: 5, unusable: true);
      await tester.tap(find.text(L10n.t('dream_run_now_btn')));
      await tester.pumpAndSettle();
      expect(find.text(L10n.t('dream_run_result_unusable')), findsOneWidget);

      api.next = const DreamRunResult(ran: true, before: 5, after: 4);
      await tester.tap(find.text(L10n.t('dream_run_now_btn')));
      await tester.pumpAndSettle();
      expect(find.text('− Dog is named Zeytin'), findsOneWidget);
      expect(find.text('+ Has a dog named Zeytin'), findsOneWidget);

      await tester.tap(find.text(L10n.t('dream_undo_btn')));
      await tester.pumpAndSettle();
      expect(api.undone, 'dream_1');
      expect(find.text(L10n.t('dream_undo_btn')), findsNothing);
    });
  }
}
