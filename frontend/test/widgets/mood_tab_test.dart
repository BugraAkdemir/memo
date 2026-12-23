import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/chat_provider.dart';
import 'package:memo_flutter/providers/mood_provider.dart';
import 'package:memo_flutter/widgets/settings/tabs/mood_tab.dart';

class _Api extends MemoApiClient {
  _Api({this.mood = false, this.selfInterest = false})
    : super(baseUrl: 'http://memo.test');

  bool mood;
  bool selfInterest;
  bool fails = false;

  @override
  Future<bool> getMoodEnabled() async => mood;
  @override
  Future<double> getMoodScore() async => 0;
  @override
  Future<bool> getSelfInterestEnabled() async => selfInterest;
  @override
  Future<bool> getSystemManagementEnabled() async => false;

  @override
  Future<void> setMoodEnabled(bool enabled) async {
    if (fails) throw Exception('down');
    mood = enabled;
  }

  @override
  Future<void> setSelfInterestEnabled(bool enabled) async =>
      selfInterest = enabled;
  @override
  Future<void> setSystemManagementEnabled(bool enabled) async {}
}

Future<void> _pump(WidgetTester tester, _Api api) async {
  tester.view.physicalSize = const Size(800, 1600);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        moodEnabledProvider.overrideWith((ref) => Stream.value(api.mood)),
        moodScoreProvider.overrideWith((ref) => Stream.value(0.0)),
      ],
      child: const MaterialApp(home: Scaffold(body: MoodTab())),
    ),
  );
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 100));
}

Switch _switch(WidgetTester tester, int i) =>
    tester.widget<Switch>(find.byType(Switch).at(i));

void main() {
  testWidgets('self-interest cannot be switched on without the engine', (
    tester,
  ) async {
    await _pump(tester, _Api());
    expect(_switch(tester, 1).onChanged, isNull);
    expect(find.text(L10n.t('mood_needs_engine')), findsOneWidget);
  });

  testWidgets('it is not called active while the engine is off', (
    tester,
  ) async {
    final api = _Api(selfInterest: true);
    await _pump(tester, api);
    expect(find.text(L10n.t('mood_active_badge')), findsNothing);
    expect(find.text(L10n.t('mood_active_now_warning')), findsNothing);
    // It can still be switched off.
    await tester.tap(find.byType(Switch).at(1));
    await tester.pump();
    expect(api.selfInterest, isFalse);
  });

  testWidgets('with the engine on it is active and says so', (tester) async {
    await _pump(tester, _Api(mood: true, selfInterest: true));
    expect(find.text(L10n.t('mood_active_badge')), findsOneWidget);
    expect(find.text(L10n.t('mood_active_now_warning')), findsOneWidget);
    expect(find.text(L10n.t('mood_needs_engine')), findsNothing);
  });

  testWidgets('a switch that could not be saved goes back', (tester) async {
    final api = _Api()..fails = true;
    await _pump(tester, api);
    await tester.tap(find.byType(Switch).first);
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));
    expect(_switch(tester, 0).value, isFalse);
  });
}
