import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart' show apiClientProvider;
import 'package:memo_flutter/widgets/calendar_notice_card.dart';
import 'package:memo_flutter/widgets/notice_card.dart';

class _Api extends MemoApiClient {
  _Api(this.notices) : super(baseUrl: 'http://127.0.0.1:1');
  List<Map<String, dynamic>> notices;
  final answers = <String>[];

  /// The backend's answer to an account without the calendar permission.
  bool refuses = false;

  @override
  Future<List<Map<String, dynamic>>> getCalendarNotices() async =>
      refuses ? throw Exception('403') : notices;

  @override
  Future<void> answerCalendarNotice(String id, String action, {String eventId = ''}) async {
    answers.add('$id:$action:$eventId');
    notices = notices.where((n) => n['id'] != id).toList();
  }
}

Map<String, dynamic> _notice(String id, String kind, {String who = '', bool conflict = false, List<String> events = const ['Meeting']}) => {
      'id': id,
      'kind': kind,
      'who': who,
      'conflict': conflict,
      'events': [
        for (final e in events) {'id': 'ev-$e', 'title': e, 'start_time': '2030-05-04T14:00:00Z'},
      ],
    };

Future<_Api> _pump(
  WidgetTester tester,
  List<Map<String, dynamic>> notices, {
  Stream<AuthGateInfo>? gate,
}) async {
  L10n.setLocale(MemoLocale.en);
  // A phone: the longest texts and the buttons have to fit.
  tester.view.physicalSize = const Size(360, 740);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  final api = _Api(notices);
  await tester.pumpWidget(
    ProviderScope(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        authGateProvider.overrideWith(
            (ref) => gate ?? Stream.value(const AuthGateInfo(AuthGateState.ok))),
      ],
      child: const MaterialApp(
        home: Scaffold(
          body: Stack(
            fit: StackFit.expand,
            children: [_Gate(), NoticeStack(children: [CalendarNoticeCard()])],
          ),
        ),
      ),
    ),
  );
  await tester.pump();
  // The first poll may run before the gate stream has spoken.
  await tester.pump(const Duration(seconds: 21));
  await tester.pump();
  return api;
}

/// Keeps the gate stream alive, as AppShell does.
class _Gate extends ConsumerWidget {
  const _Gate();
  @override
  Widget build(BuildContext context, WidgetRef ref) {
    ref.watch(authGateProvider);
    return const SizedBox.shrink();
  }
}

Future<void> _close(WidgetTester tester) async {
  await tester.pumpWidget(const SizedBox());
  await tester.pump();
}

void main() {
  testWidgets('nothing to say, nothing on the screen', (tester) async {
    await _pump(tester, []);
    expect(find.byIcon(Icons.event_outlined), findsNothing);
    await _close(tester);
  });

  testWidgets('nothing of the owner stays up after signing out, nor for the next account', (tester) async {
    final gate = StreamController<AuthGateInfo>();
    Future<void> say(AuthGateState state) async {
      gate.add(AuthGateInfo(state));
      for (var i = 0; i < 4; i++) {
        await tester.pump(const Duration(milliseconds: 20));
      }
    }

    gate.add(const AuthGateInfo(AuthGateState.ok));
    final api = await _pump(tester, [_notice('n1', 'suggest_add', who: 'Ali')], gate: gate.stream);
    expect(find.byType(NoticeCard), findsOneWidget);

    await say(AuthGateState.loginNeeded);
    expect(find.byType(NoticeCard), findsNothing);

    api.refuses = true;
    await say(AuthGateState.ok);
    await tester.pump(const Duration(seconds: 21));
    expect(find.byType(NoticeCard), findsNothing);

    await _close(tester);
    unawaited(gate.close());
  });

  testWidgets('a removed event is told and can be undone', (tester) async {
    final api = await _pump(tester, [_notice('n1', 'removed')]);
    expect(find.text(L10n.t('calendar_notice_removed')), findsOneWidget);
    expect(find.textContaining('Meeting'), findsOneWidget);
    await tester.tap(find.text(L10n.t('calendar_notice_undo')));
    await tester.pump();
    await tester.pump();
    expect(api.answers, ['n1:undo:']);
    expect(find.text(L10n.t('calendar_notice_removed')), findsNothing);
    await _close(tester);
  });

  testWidgets('a plan somebody else wrote about is a question', (tester) async {
    final api = await _pump(tester, [_notice('n1', 'suggest_add', who: 'Ali', conflict: true)]);
    expect(find.text(L10n.t('calendar_notice_suggest_add', {'who': 'Ali'})), findsOneWidget);
    expect(find.text(L10n.t('calendar_notice_conflict')), findsOneWidget);
    expect(find.text(L10n.t('calendar_notice_undo')), findsNothing);
    await tester.tap(find.text(L10n.t('calendar_add')));
    await tester.pump();
    await tester.pump();
    expect(api.answers, ['n1:accept:']);
    await _close(tester);
  });

  testWidgets('several events: only the tapped one is removed', (tester) async {
    final api = await _pump(tester, [
      _notice('n1', 'suggest_remove', events: ['Budget', 'Ali']),
    ]);
    expect(find.text(L10n.t('calendar_notice_which')), findsOneWidget);
    await tester.tap(find.textContaining('Budget'));
    await tester.pump();
    await tester.pump();
    expect(api.answers, ['n1:accept:ev-Budget']);
    await _close(tester);
  });
}
