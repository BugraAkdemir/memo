import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';

import 'package:memo_flutter/core/api_client.dart';
import 'package:memo_flutter/core/l10n.dart';
import 'package:memo_flutter/models/calendar_notice.dart';
import 'package:memo_flutter/providers/auth_gate_provider.dart';
import 'package:memo_flutter/providers/calendar_notice_provider.dart';
import 'package:memo_flutter/providers/chat_provider.dart' show apiClientProvider;
import 'package:memo_flutter/widgets/notice_card.dart';
import 'package:memo_flutter/widgets/twin_reminder_card.dart';

class _Api extends MemoApiClient {
  _Api() : super(baseUrl: 'http://127.0.0.1:1');
  Map<String, dynamic>? briefing = {
    'key': 'meeting:7',
    'kind': 'meeting',
    'title': 'Standup',
    'sections': [
      {
        'heading': 'meeting_when',
        'items': ['10:00'],
      },
    ],
  };
  List<Map<String, dynamic>> promises = [
    {'id': 'p1', 'summary': 'Send the report', 'address': 'ali@example.com'},
  ];
  final calls = <String>[];

  /// The backend's answer to an account that is not the owner's.
  bool refuses = false;

  @override
  Future<Map<String, dynamic>> getTwinReminders() async =>
      refuses ? throw Exception('403') : {'briefing': briefing, 'promises': promises};

  @override
  Future<dynamic> callTwin(String operation, Map<String, dynamic> args) async {
    calls.add('$operation:${args['key'] ?? args['id']}');
    if (operation == 'briefing_read') {
      briefing = null;
    } else {
      promises = [];
    }
    return {'ok': true};
  }
}

/// Builds [child] once the gate is open, and keeps it open, as AppShell does.
class _AfterGate extends ConsumerWidget {
  const _AfterGate({required this.child});
  final Widget child;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final open = ref.watch(authGateProvider).valueOrNull?.state == AuthGateState.ok;
    return open ? child : const SizedBox.shrink();
  }
}

void main() {
  testWidgets('a meeting note and a due promise come up and can be answered', (tester) async {
    L10n.setLocale(MemoLocale.tr);
    addTearDown(() => L10n.setLocale(MemoLocale.en));
    tester.view.physicalSize = const Size(360, 740);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.reset);
    final api = _Api();
    await tester.pumpWidget(
      ProviderScope(
        overrides: [
          apiClientProvider.overrideWithValue(api),
          authGateProvider.overrideWith((ref) => Stream.value(const AuthGateInfo(AuthGateState.ok))),
          calendarNoticesProvider.overrideWith((ref) => Stream.value(const <CalendarNotice>[])),
        ],
        child: const MaterialApp(
          home: Scaffold(
            body: _AfterGate(child: Stack(children: [NoticeStack(children: [TwinReminderCard()])])),
          ),
        ),
      ),
    );
    for (var i = 0; i < 4; i++) {
      await tester.pump(const Duration(milliseconds: 20));
    }
    final note = L10n.t('briefing_meeting_title', {'title': 'Standup'});
    expect(find.text(note), findsOneWidget);

    await tester.tap(find.text(L10n.t('twin_reminder_open')));
    await tester.pumpAndSettle();
    expect(find.text('10:00'), findsOneWidget);
    expect(api.calls, ['briefing_read:meeting:7']);
    await tester.tap(find.descendant(of: find.byType(AlertDialog), matching: find.text(L10n.t('close'))));
    await tester.pumpAndSettle();
    expect(find.text(note), findsNothing);

    expect(find.textContaining('Send the report'), findsOneWidget);
    await tester.tap(find.text(L10n.t('twin_promise_done')));
    await tester.pumpAndSettle();
    expect(api.calls.last, 'resolve_commitment:p1');
    expect(find.textContaining('Send the report'), findsNothing);
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
  });

  testWidgets('nothing of the owner stays up after signing out, nor for the next account', (tester) async {
    final gate = StreamController<AuthGateInfo>();
    final api = _Api();
    final container = ProviderContainer(
      overrides: [
        apiClientProvider.overrideWithValue(api),
        authGateProvider.overrideWith((ref) => gate.stream),
        calendarNoticesProvider.overrideWith((ref) => Stream.value(const <CalendarNotice>[])),
      ],
    );
    container.listen(authGateProvider, (_, _) {}); // AppShell holds it in the app
    Future<void> say(AuthGateState state) async {
      gate.add(AuthGateInfo(state));
      for (var i = 0; i < 4; i++) {
        await tester.pump(const Duration(milliseconds: 20));
      }
    }

    await tester.pumpWidget(
      UncontrolledProviderScope(
        container: container,
        child: const MaterialApp(
          home: Scaffold(body: Stack(children: [NoticeStack(children: [TwinReminderCard()])])),
        ),
      ),
    );
    await say(AuthGateState.ok);
    await tester.pump(const Duration(seconds: 31));
    await tester.pump();
    expect(find.text(L10n.t('twin_reminder_open')), findsOneWidget);

    await say(AuthGateState.loginNeeded);
    expect(find.byType(NoticeCard), findsNothing);

    api.refuses = true;
    await say(AuthGateState.ok);
    await tester.pump(const Duration(seconds: 31));
    expect(find.byType(NoticeCard), findsNothing);

    // The owner again: there at once, not with the next round.
    await say(AuthGateState.loginNeeded);
    api.refuses = false;
    await say(AuthGateState.ok);
    expect(find.text(L10n.t('twin_reminder_open')), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
    // Flutter before 3.50 looks for waiting timers before the tear-downs run.
    container.dispose();
    unawaited(gate.close());
  });
}
